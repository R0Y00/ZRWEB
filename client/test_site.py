"""Run against a fresh, disposable loopback server using only synthetic data."""
import io
import json
import os
import secrets
import shutil
import socket
import sqlite3
import subprocess
import tempfile
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path
from sync import Receiver

BINARY = Path(os.environ.get('ZR_BIN', 'dist/zrweb.exe')).resolve()
NO = '00012345678901234567890123'
TEXT = '第一行\n  第二行 <script>示例</script> '


class Site(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name)
        self.data = self.home / 'data'
        with socket.socket() as s:
            s.bind(('127.0.0.1', 0))
            self.addr = '127.0.0.1:' + str(s.getsockname()[1])
        self.url = 'http://' + self.addr
        self.env = dict(os.environ, ZR_DATA=str(self.data))
        subprocess.run([BINARY, 'init', self.url], check=True, env=self.env, stdout=subprocess.DEVNULL)
        self.config(Listen=self.addr)
        self.cookie = ''
        self.key = (self.data/'sync.secret').read_text().strip()
        self.start()
        self.addCleanup(self.stop)
        self.login()
        self.main, self.branch = [s['url'][len(self.url):] for s in self.dashboard()['shops']]

    def config(self, **changes):
        path = self.data / 'config.json'
        path.write_text(json.dumps({**json.loads(path.read_text(encoding='utf8')), **changes}), encoding='utf8')

    def start(self):
        self.p = subprocess.Popen([BINARY], env=self.env, stderr=subprocess.DEVNULL)
        for _ in range(12):
            try:
                self.req('/health')
                return
            except (urllib.error.URLError, ConnectionError):
                time.sleep(.03)
        self.stop()
        raise RuntimeError('startup timeout')

    def stop(self):
        if self.p.poll() is None:
            self.p.terminate()
            self.p.wait(5)
            time.sleep(.15)

    def req(self, path, body=None, status=200, auth='', **headers):
        if auth == 'admin':
            headers.update({'Cookie': self.cookie, 'X-Inbox': '1'})
        if auth == 'pc':
            headers['Authorization'] = 'Bearer ' + self.key
        if isinstance(body, dict):
            body = json.dumps(body).encode()
        try:
            r = urllib.request.urlopen(urllib.request.Request(self.url + path, body, headers), timeout=2)
        except urllib.error.HTTPError as ex:
            r = ex
        with r:
            raw = r.read()
            self.assertEqual(r.status, status, (path, raw[:300]))
            if 'Set-Cookie' in r.headers:
                self.cookie = r.headers['Set-Cookie'].split(';')[0]
            return json.loads(raw) if 'application/json' in r.headers.get('Content-Type','') else raw

    def dashboard(self):
        return self.req('/manage/dashboard', auth='admin')

    def login(self):
        self.req('/manage/login', {'password': (self.data/'admin.secret').read_text().strip()}, auth='admin')

    def api(self, path='', data=None, status=200):
        return self.req('/api/v1/submissions'+path, data, status, 'pc')

    def submit(self, entry=None, batch='01', files=(), status=200, **other):
        return self.req((entry or self.main)+'/submit', dict({'order_no': NO, 'batch': batch,
                        'requirements': TEXT, 'nonce': secrets.token_hex(16), 'files': files}, **other), status)

    def new(self, name, n, status=200):
        return self.req(self.main+'/new', {'original_name': name, 'size_bytes': n}, status).get('file_id')

    def upload(self, name, data):
        k = self.new(name, len(data))
        for offset in range(0, len(data), 2097152):
            reply = self.req(self.main+'/chunk?id='+k+'&offset='+str(offset), data[offset:offset+2097152])
        self.assertTrue(reply['complete'])
        return k

    def test_isolation_batches_and_cursor(self):
        a = self.upload('零件 1.dwg', b'AC1027 sample')
        b = self.upload('零件 1.dwg', b'AC1027 other')
        self.submit(self.branch, files=[a], status=409)
        self.submit(shop_id='branch02', status=400)
        nonce = secrets.token_hex(16)
        x = self.submit(batch='1', files=[a,b], nonce=nonce)
        self.assertEqual(x, self.submit(batch='1', files=[a,b], nonce=nonce))
        self.submit(batch='1', files=[a,b], nonce=nonce, requirements='changed', status=409)
        self.submit(self.branch)
        self.submit(batch='02')
        self.submit(batch='03', files=[self.upload('照片.png', b'fakepng')])
        self.submit(batch='03')
        self.submit(batch='05')
        self.submit(batch='02')
        with sqlite3.connect(self.data/'inbox.db') as db:
            db.execute('UPDATE subs SET stamp=?', (x['submitted_at'],))
        db.close()
        items = []
        cursor = '0'
        while True:
            d = self.api('?limit=2&cursor='+cursor)
            items += d['items']
            cursor = d['next_cursor']
            if not d['has_more']:
                break
        self.assertEqual(len({v['submission_id'] for v in items}), 7)
        self.assertEqual(items[0]['order_key'], NO)
        self.assertEqual(items[1]['order_key'], '分店02-'+NO)
        self.assertEqual(items[0]['batch_raw'], '1')
        self.assertEqual(items[0]['batch'], '01')
        self.assertEqual(items[2]['files'], [])
        self.assertEqual(items[2]['requirements'], TEXT)
        self.assertTrue(all(v['review'] for v in items[4:]))
        self.assertEqual(len(self.api('?shop_id=branch02&order_no='+NO)['items']), 1)
        self.assertEqual([(s['orders'],s['today']) for s in self.dashboard()['shops']], [(1,6),(1,1)])
        q = '/manage/orders?q=123&shop=main&state=review&date='+x['submitted_at'][:10]
        rows = self.req(q,auth='admin')['items']
        self.assertEqual((len(rows),rows[0]['count'],rows[0]['files']), (1,6,3))
        self.assertEqual(len(self.req('/manage/details?key='+NO,auth='admin')['items']),6)

    def test_chunks_download_and_ack(self):
        k = self.new('文件 A.pdf', 9)
        chunk = self.main+'/chunk?id='+k+'&offset='
        self.req(chunk+'0', b'%PDF')
        self.submit(files=[k], status=409)
        self.req(chunk+'0', b'%PDF', 409)
        self.stop()
        self.start()
        self.assertEqual(self.req(self.main+'/offset?id='+k, {})['offset'],4)
        self.req(chunk+'4', b'hello')
        sid = self.submit(files=[k])['submission_id']
        path = '/api/v1/files/'+k+'/content'
        self.req(path, status=401)
        self.assertEqual(self.req(path,None,206,'pc',Range='bytes=4-'),b'hello')
        f = self.api('/'+sid)['files'][0]
        data = {'computer_id':'test', 'submission_id':sid, 'verified_at':'2026-11-01T00:00:00Z', 'files':[]}
        for bad in [[],[dict(f,sha256='0'*64)],[f,f],[dict(f,size_bytes=10)]]:
            self.api('/'+sid+'/ack',dict(data,files=bad),409)
        data['files'] = [f]
        for _ in range(2):
            self.assertEqual(self.api('/'+sid+'/ack',data),data)
        self.assertEqual(self.api('?acknowledged=false')['items'],[])
        self.login()
        self.req('/manage/action', {'id':sid,'action':'retry'},auth='admin')
        self.assertEqual(len(self.api('?acknowledged=false')['items']),1)
        self.assertEqual(self.req('/manage/files/'+k,auth='admin'),b'%PDFhello')

    def test_limits_auth_and_entry_control(self):
        for name in ('../1.jpg', 'C:\\1.pdf','NUL.txt','test.exe','a.', '目录/1.dwg'):
            self.new(name,1,400)
        self.new('a.txt',101*1048576,413)
        for num in ('CON','分店02-ABC','/oops','a'*49,'-A','..'):
            self.submit(order_no=num,status=400)
        self.submit(self.branch, order_no='a'*44,status=400)
        self.submit(batch='0000',status=400)
        self.submit(order_no='  资料_a-001  ')
        self.assertEqual(self.api()['items'][0]['order_key'],'资料_A-001')
        self.req('/manage/orders',status=401,auth='pc')
        self.req('/api/v1/submissions',status=401,auth='admin')
        self.req('/manage/login',{},403)
        self.req('/manage/action',{'id':'main','action':'pause'},403,'admin', Origin='https://example.org')
        self.assertTrue(self.req('/manage/qr?shop=main',auth='admin').startswith(b'\x89PNG'))
        for action in ['pause','rotate','enable']:
            self.req('/manage/action',{'id':'main','action':action},auth='admin')
            self.req(self.main,status=404)
        self.req(self.branch)
        self.main = self.dashboard()['shops'][0]['url'][len(self.url):]
        self.stop()
        self.config(ReserveMiB=999999999)
        self.start()
        self.new('a.pdf',1,507)
        self.submit(status=507)

    def test_cleanup_backup_restore(self):
        k = self.upload('长'*110+' A.JPG', b'fake')
        self.submit(files=[k])
        orphan = self.upload('临时.heic', b'unused')
        cancel = self.upload('取消.docx', b'cancel')
        self.req(self.main+'/remove?id='+cancel,{})
        self.stop()
        db = sqlite3.connect(self.data/'inbox.db')
        db.execute('UPDATE files SET touched=1')
        db.commit()
        db.close()
        archive = shutil.make_archive(str(self.home/'backup'), 'gztar', self.data)
        self.data = self.home/'restored'
        shutil.unpack_archive(archive, self.data, **({'filter':'data'} if hasattr(__import__('tarfile'),'data_filter') else {}))
        self.env['ZR_DATA'] = str(self.data)
        self.start()
        for _ in range(50):
            if not (self.data/'objects'/orphan).exists():
                break
            time.sleep(.02)
        self.assertFalse((self.data/'objects'/orphan).exists())
        self.assertFalse((self.data/'objects'/cancel).exists())
        self.assertEqual(self.req('/api/v1/files/'+k+'/content',auth='pc'),b'fake')
        self.assertEqual(len(self.api('?acknowledged=false')['items']),1)

    def test_receiver_recovers_without_blocking(self):
        blob = io.BytesIO()
        with zipfile.ZipFile(blob, 'w') as z:
            z.writestr('测试.txt', b'z'*2200000)
        k = self.upload('资料.zip', blob.getvalue())
        sid = self.submit(files=[k])['submission_id']
        self.submit(self.branch)
        dest = self.home/'receiver'
        r = Receiver(self.url,self.key,dest,'demo-pc')
        r.pull()
        r.db.close()
        f = self.data/'objects'/k
        f.rename(f.with_suffix('.aside'))
        r = Receiver(self.url,self.key,dest,'demo-pc')
        self.assertEqual(r.run(),1)
        self.assertEqual([d['state'] for d in self.api()['items']],['failed','verified'])
        f.with_suffix('.aside').rename(f)
        folder = dest/'main'/sid
        folder.mkdir(parents=True, exist_ok=True)
        (folder/(k+'.part')).write_bytes(blob.getvalue()[:20000])
        self.assertEqual(r.run(),0)
        self.assertEqual((folder/'客户要求.txt').read_bytes(), TEXT.encode())
        self.assertEqual(self.api('?acknowledged=false')['items'],[])
        self.assertEqual(r.run(),0)
        r.db.close()


if __name__ == '__main__':
    unittest.main(verbosity=2)
