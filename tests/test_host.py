"""End-to-end tests only use a private, temporary host and a harmless local worker."""
import http.client
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[1]
WORKER = '''import json, os, time
from pathlib import Path
out = Path(os.environ["HOS_ONEPAGE_FILE"])
frame = dict(version="hos.page/v1", serviceId=os.environ["HOS_SERVICE_ID"],
             runId=os.environ["HOS_RUN_ID"], sequence=1, state="working",
             title="整理资料", summary="已读取两份本地样例")
tmp = out.with_suffix(".tmp")
tmp.write_text(json.dumps(frame))
tmp.replace(out)
print("fixture is ready", flush=True)
time.sleep(35)
'''


class HostTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.folder = tempfile.TemporaryDirectory(dir='/tmp')
        cls.addClassCleanup(cls.folder.cleanup)
        cls.bin = Path(cls.folder.name)
        subprocess.run(['make','web-build'],cwd=ROOT,check=True,timeout=240)
        for name in ('hos','hosd','hos-demo'):
            subprocess.run(['go','build','-buildvcs=false','-o',str(cls.bin / name),'./cmd/' + name],
                           check=True,cwd=ROOT,timeout=240)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir='/tmp')
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.env = dict(os.environ, HOS_HOME=str(self.home))
        self.proc = subprocess.Popen([self.bin / 'hosd','--foreground'], env=self.env,
                                     stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
        self.addCleanup(self.stop_daemon)
        self.service = 'fixture-worker'
        script = self.home / '隔离 示例.py'
        script.write_text(WORKER)
        self.file = self.home / 'manifest.json'
        self.manifest = dict(apiVersion='hos.dev/v1', id=self.service, version='1.0.0', kind='worker',
                             restart='never', stopGraceSeconds=2, cwd=str(self.home),
                             argv=[str(Path(sys.executable).resolve()), str(script)], profile='ai',
                             onePage={'version': 'hos.page/v1'})
        self.file.write_text(json.dumps(self.manifest))
        for _ in range(150):
            if self.proc.poll() is not None:
                self.fail('unexpected hosd exit ' + self.proc.stdout.read()[:160])
            if (self.home/'hos.sock').exists():
                return
            time.sleep(0.05)
        self.fail('socket not ready')

    def stop_daemon(self):
        if self.proc.poll() is None:
            self.proc.terminate()
        out,_ = self.proc.communicate(timeout=15)
        self.assertNotIn('#code=', out)

    def cli(self,*args,code=0):
        r = subprocess.run([self.bin/'hos', *args],env=self.env,text=True,capture_output=True,timeout=20)
        self.assertEqual(r.returncode,code,(r.stdout,r.stderr))
        if code:return r.stderr
        return json.loads(r.stdout) if r.stdout.strip() else None

    def test_real_worker_lifecycle(self):
        self.assertEqual(self.cli('list')['items'],[])
        added=self.cli('apply','-f',self.file,'--request-key','one')
        self.assertEqual(added['revision'],1)
        self.assertEqual(self.cli('apply','-f',self.file,'--request-key','one'),added)
        self.assertIn('REVISION_MISMATCH', self.cli('apply','-f',self.file, code=4))
        self.assertEqual(self.cli('inspect',self.service)['observed'],'stopped')
        op=self.cli('start',self.service,'--no-wait')
        self.assertIn('operationId', op)
        for _ in range(100):
            if self.cli('operation',op['operationId'])['state']=='succeeded':break
            time.sleep(0.05)
        running=self.cli('inspect',self.service)
        self.assertEqual(running['observed'],'running')
        self.assertGreater(running['pid'],1)
        for _ in range(50):
            page=self.cli('page',self.service)
            if page.get('snapshot') and self.cli('metrics',self.service)['samples']:break
            time.sleep(0.15)
        self.assertEqual(page['snapshot']['runId'],running['runId'])
        self.assertEqual(page['snapshot']['title'],'整理资料')
        self.assertTrue(self.cli('metrics',self.service)['samples'])
        self.assertIn('fixture is ready',str(self.cli('logs',self.service,'--tail','10')))
        self.assertEqual(self.cli('boost',self.service,'--rss-mib','512','--minutes','1')['mode'],'alert')
        self.assertEqual(self.cli('stop',self.service)['state'],'succeeded')
        self.assertEqual(self.cli('inspect',self.service)['observed'],'stopped')
        self.cli('remove',self.service)
        self.assertEqual(self.cli('list')['items'],[])

    def test_sessions_optimistic_writes_and_events(self):
        url=urlsplit(self.cli('ui','--json')['url'])
        self.assertEqual(url.hostname,'127.0.0.1')
        code=url.fragment.split('=',1)[1]
        origin='http://'+url.netloc
        def request(method,path,body=None,expected=200,**headers):
            conn=http.client.HTTPConnection(url.netloc,timeout=6)
            self.addCleanup(conn.close)
            conn.request(method,'/api/v1/'+path,json.dumps(body) if body else None,headers)
            r=conn.getresponse()
            self.assertEqual(r.status,expected,path)
            return r
        request('GET','services',expected=401)
        auth=request('POST','session',dict(code=code),Origin=origin,**{'Content-Type':'application/json'})
        cookie=auth.getheader('Set-Cookie').split(';')[0]
        csrf=json.load(auth)['csrf']
        self.assertTrue(csrf)
        request('GET','services',Cookie=cookie)
        path='services/'+self.service
        headers={'Origin':origin,'Cookie':cookie,'Content-Type':'application/json','X-CSRF-Token':csrf,
                 'Idempotency-Key':'web-add','If-None-Match':'*'}
        request('PUT',path,self.manifest,expected=201,**headers)
        request('PUT',path,self.manifest,expected=201,**headers)
        request('PUT',path,self.manifest,expected=412,**{**headers,'Idempotency-Key':'other'})
        r=request('GET','events',Cookie=cookie,**{'Last-Event-ID':'0'})
        self.assertIn('text/event-stream',r.getheader('Content-Type'))
        event=r.readuntil(b'\n\n') if hasattr(r,'readuntil') else b''.join(r.readline() for _ in range(4))
        self.assertIn(b'id: 1',event)
        reset=request('GET','events',Cookie=cookie,**{'Last-Event-ID':'9999'})
        self.assertIn(b'event: reset',b''.join(reset.readline() for _ in range(3)))
        request('GET',path+'/logs',expected=401)
        request('GET','ui',expected=404,Cookie=cookie)
        request('POST','session',dict(code=code),expected=401,Origin=origin,**{'Content-Type':'application/json'})
        r=request('GET',path+'/one-page',Cookie=cookie)
        etag=r.getheader('ETag')
        self.assertTrue(etag)
        request('GET',path+'/one-page',expected=304,Cookie=cookie,**{'If-None-Match':etag})
        update={**headers,'If-Match':'"1"','Idempotency-Key':'change'}
        del update['If-None-Match']
        request('PUT',path,dict(self.manifest,version='1.0.1'),expected=200,**update)
        request('PUT',path,dict(self.manifest,version='1.0.2'),expected=409,**update)
        request('PUT',path,dict(self.manifest,version='1.0.3'),expected=412,
                **{**update,'Idempotency-Key':'stale'})
        resumed=request('GET','events',Cookie=cookie,**{'Last-Event-ID':'1'})
        self.assertIn(b'id: 2\n',resumed.readline())
        request('POST',path+'/actions',dict(action='start',extra=True),expected=422,**update)
        request('POST',path+'/actions',dict(action='start'),expected=403,**{**update,'X-CSRF-Token':'bad'})
        self.assertEqual(self.cli('inspect',self.service)['observed'],'stopped')



    def reboot(self):
        self.stop_daemon()
        self.proc=subprocess.Popen([self.bin/'hosd','--foreground'],env=self.env,
                                   stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
        for _ in range(160):
            if self.proc.poll() is not None:
                self.fail('reboot failed')
            if (self.home/'hos.sock').is_socket():
                check = subprocess.run([self.bin/'hos','doctor'], env=self.env, capture_output=True, timeout=8)
                if check.returncode == 0:
                    return
            time.sleep(0.05)
        self.fail('restart timeout')

    def test_recovery_and_private_home(self):
        self.assertEqual((self.home/'hos.sock').stat().st_mode & 0o777,0o600)
        other=subprocess.run([self.bin/'hosd','--foreground'],env=self.env,capture_output=True,timeout=10)
        self.assertNotEqual(other.returncode,0)
        self.cli('apply','-f',self.file)
        self.cli('start',self.service)
        before=self.cli('inspect',self.service)['runId']
        self.reboot()
        for _ in range(100):
            state=self.cli('inspect',self.service)
            if state['observed']=='running':break
            time.sleep(0.07)
        self.assertEqual(state['observed'],'running')
        self.assertNotEqual(state['runId'],before)
        self.cli('stop',self.service)
        self.reboot()
        self.assertEqual(self.cli('inspect',self.service)['desired'],'stopped')
        self.assertIsNone(self.cli('page',self.service)['snapshot'])
        # No link or raw argument is emitted on refusal.
        self.manifest['argv'].append('--token=private-sentinel')
        self.file.write_text(json.dumps(self.manifest))
        denied=self.cli('apply','-f',self.file,'--revision','1',code=2)
        self.assertNotIn('private-sentinel',denied)
        self.assertEqual(self.cli('inspect',self.service)['revision'],1)

    def test_job_history_replay_and_isolation(self):
        script=Path(self.manifest['argv'][1])
        script.write_text(WORKER.replace('working','succeeded').replace('time.sleep(35)',''))
        self.manifest.pop('restart')
        self.manifest.update(kind='job',dailyUTC='01:30')
        self.file.write_text(json.dumps(self.manifest))
        self.cli('apply','-f',self.file)
        self.cli('run',self.service,'--key','local-1')
        for _ in range(100):
            if self.cli('inspect',self.service)['observed']=='succeeded':break
            time.sleep(0.07)
        last=self.cli('page',self.service)
        self.assertEqual(last['freshness'],'history')
        self.assertEqual(last['snapshot']['state'],'succeeded')
        self.reboot()
        self.assertEqual(self.cli('page',self.service),last)
        self.assertIn('LOGICAL_KEY_RESERVED', self.cli('run',self.service,'--key','local-1',code=4))
        self.cli('remove',self.service)
        self.cli('apply','-f',self.file)
        self.assertIsNone(self.cli('page',self.service)['snapshot'])

    def test_terminal_frame_and_live_revision(self):
        self.manifest['healthPort']=32101
        self.file.write_text(json.dumps(self.manifest))
        self.cli('apply','-f',self.file)
        self.cli('start',self.service)
        self.manifest['healthPort']=32102
        self.file.write_text(json.dumps(self.manifest))
        self.cli('apply','-f',self.file,'--revision','1')
        view=self.cli('inspect',self.service)
        self.assertEqual(view['revision'],2)
        self.assertEqual(view['activeRevision'],1)
        self.assertEqual(view['healthPort'],32101)
        self.cli('stop',self.service)
        self.assertEqual(self.cli('inspect',self.service)['healthPort'],32102)

    def test_bad_job_final(self):
        # Allow exit only after the host really persisted an intermediate frame.
        wait = '''deadline = time.monotonic() + 20
while time.monotonic() < deadline and not Path('finish').exists():
    time.sleep(0.05)
'''
        Path(self.manifest['argv'][1]).write_text(WORKER.replace('time.sleep(35)',wait))
        self.manifest.pop('restart')
        self.manifest.update(kind='job',dailyUTC='01:30')
        self.file.write_text(json.dumps(self.manifest))
        self.cli('apply','-f',self.file)
        self.cli('run',self.service,'--key','bad-final')
        for _ in range(95):
            prior = self.cli('page',self.service)
            if prior.get('snapshot'):
                break
            time.sleep(0.1)
        self.assertEqual(prior['freshness'],'fresh')
        (self.home / 'finish').touch()
        for _ in range(110):
            state=self.cli('inspect',self.service)
            if state['observed']=='succeeded':break
            time.sleep(0.07)
        self.assertEqual(state['observed'],'succeeded')
        page=self.cli('page',self.service)
        self.assertEqual(page['freshness'],'error')
        self.assertEqual(page['snapshot']['runId'],state['lastRunId'])

    def test_action_timeout_and_retry(self):
        self.cli('apply','-f',self.file)
        self.cli('start',self.service,'--timeout','1ns',code=6)
        self.cli('start',self.service)
        before=self.cli('inspect',self.service)
        self.cli('restart',self.service)
        self.assertIn('RUN_CHANGED', self.cli('stop',self.service,'--expected-run-id',before['runId'],
                                               '--request-key','late-stop',code=4))
        self.cli('stop',self.service)
        for _ in range(2):
            self.cli('remove',self.service,'--revision','1','--request-key','remove-once')

    def test_list_pagination(self):
        # Exercise the same Unix endpoint as hos list through a real page boundary.
        import socket
        for i in range(101):
            service=f"redis-{i:03d}"
            data=dict(apiVersion='hos.dev/v1',id=service,kind='managed',version='0.1.0',
                      adapterRef='redis-readonly')
            client=http.client.HTTPConnection('localhost',timeout=5)
            with socket.socket(socket.AF_UNIX) as s:
                s.settimeout(5)
                s.connect(str(self.home/'hos.sock'))
                client.sock=s
                client.request('PUT','/api/v1/services/'+service,json.dumps(data),
                               {'If-None-Match':'*','Content-Type':'application/json',
                                'Idempotency-Key':'add-'+service})
                response=client.getresponse()
                response.read()
                self.assertEqual(response.status,201)
                client.close()
        self.assertEqual([v['id'] for v in self.cli('list')['items']],
                         [f"redis-{i:03d}" for i in range(101)])

    def test_projection_commit_and_expiry(self):
        result=subprocess.run(['go','test','-count=1','-v','./internal/host'],cwd=ROOT,
                              text=True,capture_output=True,timeout=120)
        self.assertEqual(result.returncode,0,result.stdout+result.stderr)
        for name in ('RetryProjectionAfterRollback','OverrideOnceAfterReopen','PreflightRejectsLinks',
                     'UnverifiedRunCannotStayFresh'):
            self.assertIn('--- PASS: Test'+name+' ',result.stdout)

    def test_smoke_entry(self):
        script=ROOT/'tools'/'try-m1.sh'
        safe_env=dict(self.env,HOS_BIN_DIR=str(self.bin))
        result=subprocess.run(['bash',script,'--check'],cwd=ROOT,env=safe_env,
                              text=True,capture_output=True,timeout=45)
        self.assertEqual(result.returncode,0,result.stdout+result.stderr)
        self.assertIn('PASS demo-brief',result.stdout)
        self.assertNotIn('#code=',result.stdout+result.stderr)
        self.assertEqual(self.cli('list')['items'],[])
        denied=subprocess.run(['bash',script,'--unknown'],env=safe_env,capture_output=True,timeout=5)
        self.assertEqual(denied.returncode,2)

    def test_managed_readonly_and_guards(self):
        managed=dict(apiVersion='hos.dev/v1',id='shared-redis',kind='managed',
                     version='0.1.0',adapterRef='redis-readonly')
        self.file.write_text(json.dumps(managed))
        self.cli('apply','-f',self.file)
        view=self.cli('inspect','shared-redis')
        self.assertEqual(view['observed'],'unknown')
        self.assertEqual(view['capabilities'],[])
        self.assertIn('READ_ONLY',self.cli('start','shared-redis',code=2))
        self.assertIn('READ_ONLY',self.cli('boost','shared-redis','--rss-mib','1','--minutes','1',code=2))
        self.assertNotIn('pid',view)

    def test_adopt_after_crash(self):
        # Reap only this test's orphaned children on Linux CI.
        import ctypes
        if sys.platform == 'linux':
            libc = ctypes.CDLL(None)
            prior = ctypes.c_int()
            self.assertEqual(libc.prctl(37, ctypes.byref(prior), 0, 0, 0), 0)
            self.assertEqual(libc.prctl(36, 1, 0, 0, 0), 0)
            def collect():
                until = time.monotonic() + 5
                while time.monotonic() < until:
                    try:
                        pid, _ = os.waitpid(-1, os.WNOHANG)
                        if not pid:
                            time.sleep(0.05)
                    except ChildProcessError:
                        break
                libc.prctl(36, prior.value, 0, 0, 0)
            self.addCleanup(collect)
            # Stop the newly adopted service before collecting children.
            self.addCleanup(self.stop_daemon)
        self.manifest['argv'] = [str((self.bin / 'hos-demo').resolve())]
        self.manifest['id'] = 'demo-brief'
        self.file.write_text(json.dumps(self.manifest))
        self.cli('apply', '-f', self.file)
        self.cli('start', 'demo-brief')
        first = self.cli('inspect', 'demo-brief')
        for _ in range(120):
            if self.cli('logs', 'demo-brief')['lines']:
                break
            time.sleep(0.05)
        self.proc.kill()
        self.proc.wait(timeout=6)
        self.reboot()
        for _ in range(120):
            latest = self.cli('inspect', 'demo-brief')
            logs = self.cli('logs', 'demo-brief')['lines']
            if len(logs) > 1 and latest.get('page', {}).get('title'):
                break
            time.sleep(0.1)
        self.assertEqual(first['runId'], latest.get('runId'))
        self.assertEqual(first['pid'], latest.get('pid'))
        self.assertEqual(latest['observed'], 'running')
        self.assertGreater(len(logs), 1)
        self.assertEqual(self.cli('page', 'demo-brief')['snapshot']['runId'], first['runId'])
        self.cli('stop', 'demo-brief')
        self.assertEqual(self.cli('inspect', 'demo-brief')['observed'], 'stopped')

    def test_live_catalog(self):
        # The real runner starts a separate daemon so browser control cannot touch an existing home.
        out=ROOT/'evidence'
        out.mkdir(exist_ok=True)
        dest=tempfile.mkdtemp(dir=out,prefix='live-catalog-')
        result=subprocess.run(['node','web/live.mjs'],cwd=ROOT,
            env=dict(self.env,HOS_BIN_DIR=str(self.bin),HOS_EVIDENCE_DIR=dest),
            capture_output=True,text=True,timeout=105)
        self.assertEqual(result.returncode,0,result.stderr)
        self.assertIn('PASS live catalog',result.stdout)
        for shot in ['catalog-1440.png','report-1440.png','catalog-390.png','logs-390.png']:
            self.assertGreater((Path(dest)/shot).stat().st_size,5000)


if __name__ == '__main__':
    unittest.main()
