"""Synthetic ZRWEB delivery. No real file input, production credentials or automatic publish."""
import argparse
import hashlib
import io
import json
from pathlib import Path
import re
import urllib.error
import urllib.request
from urllib.parse import urlsplit
import uuid
import zipfile


class Direct(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def sha(data):
    return hashlib.sha256(data).hexdigest()


def main():
    p = argparse.ArgumentParser()
    p.add_argument('site', help='Origin of the isolated server')
    p.add_argument('--shop', choices=['main', 'branch02'], default='main')
    p.add_argument('--key-file', type=Path, required=True)
    p.add_argument('--version', default='V1')
    p.add_argument('--package', default='bundle')
    p.add_argument('--publish-test', action='store_true')
    a = p.parse_args()
    u = urlsplit(a.site)
    if not u.hostname or u.username or u.query or u.fragment or u.path.strip('/') or not (
            u.scheme == 'https' or (u.scheme == 'http' and u.hostname in ('127.0.0.1', 'localhost'))):
        p.error('Expected an HTTPS origin or local loopback')
    if a.key_file.name != a.shop + '-final-test.secret' or not re.fullmatch('V[0-9]{1,5}', a.version):
        p.error('Use the matching final-test key and a version such as V1')
    token = a.key_file.read_text().strip()
    opener = urllib.request.build_opener(Direct())

    def call(path, body=None, headers=None):
        raw = isinstance(body, bytes)
        data = body if raw or body is None else json.dumps(body, sort_keys=True).encode()
        hdr = {'Authorization': 'Bearer ' + token, **(headers or {})}
        if data is not None:
            hdr['Idempotency-Key'] = uuid.uuid4().hex
            hdr['Content-Type'] = 'application/octet-stream' if raw else 'application/json'
        req = urllib.request.Request(a.site.rstrip('/') + '/api/v1/' + path, data, hdr,
                                     method='PUT' if raw else 'GET' if body is None else 'POST')
        try:
            with opener.open(req, timeout=180) as response:
                return json.load(response)
        except urllib.error.HTTPError as err:
            raise SystemExit(f'HTTP {err.code}, request_id={err.headers.get("X-Request-ID")}') from None

    no = '000123'
    obj = call('deliveries', {'shop_id': a.shop, 'order_no': no, 'test': True, 'kind': 'final',
                              'package_key': a.package, 'order_key': ('分店02-' if a.shop == 'branch02' else '') + no})
    if obj['test'] is not True or obj['shop_id'] != a.shop:
        raise SystemExit('Unexpected scope')
    path = 'deliveries/' + obj['delivery_id']
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w') as z:
        data = (a.shop + a.package + a.version).encode()
        z.writestr(zipfile.ZipInfo('示例.txt'), (data * (2300000 // len(data) + 1))[:2300000])
    content = buf.getvalue()
    meta = call(path + '/uploads', {'version': a.version, 'filename': '演示资料.zip',
                                     'size_bytes': len(content), 'sha256': sha(content)})
    up = 'uploads/' + meta['upload_id']
    progress = call(up)
    step = progress['chunk_size']
    for i in range(progress['offset'], len(content), step):
        part = content[i:i+step]
        call(f'{up}/parts/{i//step}', part, {'Content-Range': f'bytes {i}-{i+len(part)-1}/{len(content)}',
                                             'X-Part-SHA256': sha(part)})
    result = call(up + '/complete', {})
    if result['sha256'] != sha(content) or result['size_bytes'] != len(content):
        raise SystemExit('Digest mismatch')
    print(obj['delivery_id'], result['version_id'], result['state'], result['sha256'])
    if a.publish_test and result['state'] == 'ready':
        pub = call(path + '/publish', {'revision': obj['revision'], 'version_id': result['version_id'],
                   'approval_id': 'demo-' + uuid.uuid4().hex, 'sha256': sha(content),
                   'manifest_confirmed': True, 'unchanged': True, 'not_cancelled': True,
                   'reviewed': True, 'accepted': True, 'total_fen': 1, 'paid_fen': 1})
        print('Test link state:', pub['state'], 'revision:', pub['revision'], 'See the isolated admin page.')


if __name__ == '__main__':
    main()
