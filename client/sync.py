"""One-shot example receiver. Python 3.10+, standard library only."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import urllib.parse
import urllib.request
from datetime import datetime, timezone


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Receiver:
    def __init__(self, url, key, root, pc):
        self.base = url.rstrip('/') + '/api/v1/'
        u = urllib.parse.urlsplit(url)
        if not (u.scheme == 'https' or (u.scheme == 'http' and u.hostname in ('localhost', '127.0.0.1'))):
            raise ValueError('Use an HTTPS endpoint')
        self.opener = urllib.request.build_opener(NoRedirect())
        self.headers = {'Authorization': 'Bearer ' + key}
        self.pc = pc
        self.root = root.resolve()
        self.root.mkdir(parents=True, exist_ok=True)
        self.db = sqlite3.connect(self.root / 'queue.db')
        self.db.executescript("""
        CREATE TABLE IF NOT EXISTS queue(id TEXT PRIMARY KEY, payload TEXT, done INTEGER DEFAULT 0);
        CREATE TABLE IF NOT EXISTS config(name TEXT PRIMARY KEY, value TEXT);
        """)
        with self.db:
            self.db.execute("INSERT OR IGNORE INTO config VALUES('site',?)", (self.base,))
            if self.db.execute("SELECT value FROM config WHERE name='site'").fetchone()[0] != self.base:
                raise ValueError("Use a separate destination for each site")

    def request(self, path, data=None, headers=None):
        body = None if data is None else json.dumps(data).encode()
        req = urllib.request.Request(self.base + path, body,
                                     {**self.headers, 'Content-Type': 'application/json', **(headers or {})})
        return self.opener.open(req, timeout=90)

    def api(self, path, data=None):
        with self.request(path, data) as response:
            return json.load(response)

    def pull(self, recovery=False):
        row = self.db.execute("SELECT value FROM config WHERE name='cursor'").fetchone()
        cursor = '0' if recovery or not row else row[0]
        while True:
            data = self.api('submissions?limit=50&cursor=' + cursor + ('&acknowledged=false' if recovery else ''))
            with self.db:
                for item in data['items']:
                    self.db.execute("""INSERT INTO queue(id,payload) VALUES(?,?)
                    ON CONFLICT(id) DO UPDATE SET payload=excluded.payload,done=0""",
                                    (item['submission_id'], json.dumps(item, ensure_ascii=False)))
                cursor = data['next_cursor']
                if not recovery:
                    self.db.execute("INSERT OR REPLACE INTO config VALUES('cursor',?)", (cursor,))
            if not data['has_more']:
                break

    @staticmethod
    def matches(path, info):
        if not path.exists() or path.stat().st_size != info['size_bytes']:
            return False
        h = hashlib.sha256()
        with path.open('rb') as f:
            for data in iter(lambda: f.read(262144), b''):
                h.update(data)
        return h.hexdigest() == info['sha256']

    def download(self, folder, info):
        fid = info['file_id']
        if not re.fullmatch('file_[0-9a-f]{32}', fid):
            raise ValueError('invalid id')
        if info['state'] != 'available':
            raise ValueError('not available')
        # Never trust the supplied filename as a local path.
        original = info['original_name']
        suffix = re.search(r'\.[A-Za-z0-9]{1,10}$', original)
        ext = suffix.group() if suffix else '.bin'
        label = re.sub(r'[^\w -]', '_', original[:-len(ext)])[:28]
        dest = folder / (fid + '_' + label + ext)
        if dest.exists():
            if not self.matches(dest, info):
                raise ValueError('local file conflict')
            return dest.name
        tmp = folder / (fid + '.part')
        offset = tmp.stat().st_size if tmp.exists() else 0
        if offset >= info['size_bytes'] and not self.matches(tmp, info):
            tmp.unlink()
            offset = 0
        if offset < info['size_bytes']:
            with self.request('files/' + fid + '/content', headers={'Range': f'bytes={offset}-'}) as r:
                if r.status == 206 and not r.headers.get('Content-Range', '').startswith(f'bytes {offset}-'):
                    raise ValueError('unexpected range')
                with tmp.open('ab' if r.status == 206 else 'wb') as f:
                    for data in iter(lambda: r.read(262144), b''):
                        f.write(data)
                    f.flush()
                    os.fsync(f.fileno())
        if not self.matches(tmp, info):
            if tmp.stat().st_size >= info['size_bytes']:
                tmp.unlink()
            raise ValueError('verification failed')
        tmp.rename(dest)
        return dest.name

    def save(self, item):
        sid = item['submission_id']
        if not re.fullmatch('sub_[a-f0-9]{32}', sid) or item['shop_id'] not in ('main', 'branch02'):
            raise ValueError('unexpected id')
        path = 'submissions/' + sid + '/'
        if not item['ack']:
            self.api(path + 'status', {'state': 'downloading'})
        folder = self.root / item['shop_id'] / sid
        folder.mkdir(exist_ok=True, parents=True)
        files = []
        for info in item['files']:
            info['local_name'] = self.download(folder, info)
            files.append({k: info[k] for k in ('file_id', 'size_bytes', 'sha256')})
        if len(files) != item['file_count']:
            raise ValueError('incomplete manifest')
        for name, content in [('manifest.json', json.dumps(item, ensure_ascii=False, indent=2)),
                              ('客户要求.txt', item['requirements'])]:
            tmp = folder / (name + '.part')
            with tmp.open('wb') as f:
                f.write(content.encode())
                f.flush()
                os.fsync(f.fileno())
            tmp.replace(folder / name)
        self.api(path + 'ack', {'submission_id': sid, 'computer_id': self.pc,
                               'verified_at': datetime.now(timezone.utc).isoformat(), 'files': files})

    def run(self):
        self.pull()
        self.pull(recovery=True)
        failures = 0
        for sid, raw in self.db.execute('SELECT id,payload FROM queue WHERE done=0 ORDER BY rowid').fetchall():
            try:
                self.save(json.loads(raw))
                with self.db:
                    self.db.execute('UPDATE queue SET done=1 WHERE id=?', (sid,))
                print('Verified', sid)
            except Exception as ex:
                failures += 1
                print('Retry later', sid, type(ex).__name__)
                try:
                    self.api('submissions/' + sid + '/status', {'state': 'failed', 'reason': type(ex).__name__})
                except Exception:
                    pass
        return int(bool(failures))


if __name__ == '__main__':
    p = argparse.ArgumentParser()
    p.add_argument('url')
    p.add_argument('root', type=Path, help='Dedicated empty test directory')
    p.add_argument('--key-file', type=Path, required=True)
    p.add_argument('--pc', default='test-pc')
    args = p.parse_args()
    receiver = Receiver(args.url, args.key_file.read_text().strip(), args.root, args.pc)
    raise SystemExit(receiver.run())
