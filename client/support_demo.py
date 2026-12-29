"""Replay the supplied fixtures or drive a disposable local support-lab. Python 3.10+."""
import argparse
import datetime as dt
import hashlib
import http.client
import json
import os
from pathlib import Path
import random
import sqlite3
import tempfile
import time
from urllib.parse import urlencode

fixture = json.loads(Path(__file__).with_name("support_examples.json").read_text(encoding="utf-8"))
sample = fixture["examples"]
states = sample["states"]
shops = ("main", "branch02")
calls = 0


def require(value, message):
    if not value:
        raise SystemExit(message)


def inbox(folder):
    con = sqlite3.connect(folder / "replay.db")
    con.executescript("""
        CREATE TABLE IF NOT EXISTS feed(shop, id, doc, PRIMARY KEY(shop,id));
        CREATE TABLE IF NOT EXISTS position(shop PRIMARY KEY, cursor);
        CREATE TABLE IF NOT EXISTS writes(step PRIMARY KEY, body);
    """)
    return con


def receive(con, shop, page):
    with con:
        for event in page["items"]:
            require(event["shop_id"] == shop and event["test"] is True, "unexpected environment")
            con.execute("INSERT OR IGNORE INTO feed VALUES(?,?,?)",
                        (shop, event["event_id"], json.dumps(event)))
        con.execute("INSERT OR REPLACE INTO position VALUES(?,?)", (shop, page["next_cursor"]))


def replay(folder):
    con = inbox(folder)
    for page in sample["pages"]:
        for _ in range(2):
            receive(con, page["items"][0]["shop_id"], page)
        con.close()
        con = inbox(folder)
    result = dict(orders=[], unique_inbound=0, prior_to_start=[], after_start=[], unknown_start=[],
                  owner_handover_count_change=0, model_calls=0, work_orders=0)
    for v, key in zip(states, ("main_messages", "branch_messages")):
        result["orders"].append(v["order_key"])
        start = v.get("context", {}).get("first_started_at")
        for m in sample[key]["items"]:
            for f in m["files"]:
                buf = fixture["fixture_text_by_attachment"][f["attachment_id"]].encode()
                verify(f, buf)
            group = "unknown_start" if not start else (
                "prior_to_start" if m["received_at"] < start else "after_start")
            result[group].append(m["message_id"])
    result["unique_inbound"] = con.execute("SELECT count(*) FROM feed").fetchone()[0]
    require(result == fixture["expected"], "fixture mismatch")
    con.close()
    print("Offline synthetic replay only", json.dumps(result, ensure_ascii=False))


def verify(file, buf):
    require(len(buf) == file["size_bytes"] and hashlib.sha256(buf).hexdigest() == file["sha256"],
            "attachment size or digest mismatch")


def request(shop, path, role="read", body=None, key=None, offset=None):
    global calls
    token = (args.lab / "support-test" / "keys" / f"{shop}-{role}.secret").read_text().strip()
    headers = {"Authorization": "Bearer " + token}
    method = "GET"
    if body is not None:
        headers.update({"Idempotency-Key": key, "Content-Type": "application/json"})
        method = "PUT" if role == "project" else "POST"
    if offset is not None:
        headers["Range"] = f"bytes={offset}-"
    for attempt in range(5):
        conn = http.client.HTTPConnection("127.0.0.1", 18787, timeout=35)
        delay = random.uniform(0.5, 1) * 2**attempt
        try:
            calls += 1
            conn.request(method, "/api/v1/support/" + path, body, headers)
            res = conn.getresponse()
            raw = res.read()
            if res.status in (200, 206):
                if offset is not None:
                    return res.status, res.getheader("Content-Range"), raw
                return json.loads(raw)
            if res.status == 429:
                delay = max(delay, int(res.getheader("Retry-After", "10")))
            elif res.status < 500:
                raise SystemExit(f"{method} {path.split('?')[0]} HTTP {res.status}, "
                                 f"request {res.getheader('X-Request-ID')} – manual review")
        except (OSError, http.client.HTTPException):
            pass
        finally:
            conn.close()
        if attempt < 4:
            time.sleep(delay)
    raise SystemExit("Retry limit reached. Pending operation retained for manual review.")


def fetch_file(folder, shop, file):
    fid, size = file["attachment_id"], file["size_bytes"]
    require(fid in fixture["fixture_text_by_attachment"], "unexpected attachment")
    dst = folder / (shop + "-" + fid)
    if dst.exists():
        return verify(file, dst.read_bytes())
    tmp = dst.with_suffix(".part")
    if not tmp.exists():
        tmp.write_bytes(b"")
    offset = tmp.stat().st_size
    if offset < size:
        status, span, buf = request(shop, f"files/{fid}/content", offset=offset)
        if status == 206:
            require(span == f"bytes {offset}-{size-1}/{size}", "invalid range")
        with tmp.open("ab" if status == 206 else "wb") as out:
            out.write(buf)
            out.flush()
            os.fsync(out.fileno())
    verify(file, tmp.read_bytes())
    os.replace(tmp, dst)


def sync(con, shop):
    row = con.execute("SELECT cursor FROM position WHERE shop=?", (shop,)).fetchone()
    cursor = row[0] if row else "0"
    while True:
        page = request(shop, "events?" + urlencode({"cursor": cursor, "limit": 2}))
        receive(con, shop, page)
        cursor = page["next_cursor"]
        if not page["has_more"]:
            break


def online():
    require((args.lab / ".support-lab").is_file(), "requires a disposable support-lab")
    folder = args.lab / "demo-pc"
    folder.mkdir(mode=0o700, exist_ok=True)
    con = inbox(folder)
    for shop, expected in zip(shops, states):
        snap = request(shop, "bootstrap")
        require(len(snap["conversations"]) == 1 and not snap["next_page"], "use a dedicated lab")
        v = snap["conversations"][0]
        require(v["test"] is True and v["shop_id"] == shop and v["order_key"] == expected["order_key"]
                and v["conversation_id"] == expected["conversation_id"], "not the synthetic lab")
        sync(con, shop)
        msgs = request(shop, "conversations/" + v["conversation_id"] + "/messages")["items"]
        for m in msgs:
            for file in m["files"]:
                fetch_file(folder, shop, file)

    def write(name, path, role, **updates):
        step = next(x for x in fixture["main_order_steps"] if x["request"] == name)
        key = step["idempotency_key"]
        body = json.dumps(dict(sample[name], **updates), sort_keys=True).encode()
        with con:
            con.execute("INSERT OR IGNORE INTO writes VALUES(?,?)", (key, body))
            body = con.execute("SELECT body FROM writes WHERE step=?", (key,)).fetchone()[0]
        first = request("main", path, role, body, key)
        require(first == request("main", path, role, body, key), "replay diverged")
        return first

    base = "conversations/" + states[0]["conversation_id"]
    # Preserve the relative timing even on a machine with a different clock.
    ctx = json.loads(json.dumps(sample["status_request"]))
    zone = dt.timezone(dt.timedelta(hours=8))
    current = dt.datetime.now(zone).replace(microsecond=0)
    first = request("main", base + "/messages")["items"][0]["received_at"]
    source = sample["main_messages"]["items"][0]["received_at"]
    delta = dt.datetime.fromisoformat(first) - dt.datetime.fromisoformat(source)
    def shifted(value):
        return (dt.datetime.fromisoformat(value) + delta).isoformat()
    ctx["first_started_at"] = shifted(ctx["first_started_at"])
    for name in ("customer_seen", "verified_version"):
        ctx[name]["at"] = shifted(ctx[name]["at"])
    ctx["as_of"] = current.isoformat()
    write("status_request", base + "/context", "project", **ctx)
    write("read", base + "/read", "read")
    lease = write("claim", base + "/claim", "reply")
    posted = write("reply", base + "/messages", "reply", lease_id=lease["lease_id"])
    case = write("create", base + "/cases", "operate")
    path = "cases/" + case["case_id"]
    detail = dict(sample["update"]["detail"], customer_seen=ctx["customer_seen"])
    updated = write("update", path + "/actions", "operate", detail=detail)
    con.close()
    con = inbox(folder)
    for shop in shops:
        sync(con, shop)
    v = request("main", base)
    msgs = request("main", base + "/messages")["items"]
    require(v["case_ids"] == [case["case_id"]] and request("main", path) == updated,
            "unexpected case or revision")
    require([m for m in msgs if m["sender"] == "merchant"] == [posted], "unexpected reply count")
    require(v["context"]["recorded_count"] == 0, "unexpected handover count")
    for shop, doc in con.execute("SELECT shop,doc FROM feed ORDER BY rowid"):
        event = json.loads(doc)
        print(shop, event["seq"], event["type"])
    con.close()
    print(f"Local lab only, {calls} HTTP calls, 1 reply, 1 case, 0 recorded handovers")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--lab", type=Path, help="new disposable local support-lab data directory")
    args = parser.parse_args()
    if args.lab:
        online()
    else:
        with tempfile.TemporaryDirectory() as directory:
            replay(Path(directory))
