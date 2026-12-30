#!/usr/bin/env python3
"""Drives the mode "Proxy" through what people do with it: SOCKS5 and HTTP, a password, other devices, a port that is taken, another mode.

  python3 build/test/doors.py

It builds the development server and a far end on this computer. Nothing on the computer is changed. About a minute."""
import json, os, pathlib, socket, subprocess, sys, tempfile, time, urllib.request

APP = pathlib.Path(__file__).resolve().parents[2]
P, D = "8875", tempfile.mkdtemp(prefix="rah-doors-")
os.mkdir(D + "/far"); os.mkdir(D + "/data")
for out, args in (("rah-dev", ["-race", "."]), ("farend", ["-tags", "lab", "./cmd/farend"])):
    subprocess.run(["go", "build", *args[:-1], "-o", f"{D}/{out}", args[-1]], cwd=APP, check=True, stderr=subprocess.DEVNULL)
FAR = os.environ.get("FAREND", D + "/farend")
far = subprocess.Popen([FAR, D + "/far"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL); time.sleep(4)
links = "\n".join(l for l in open(D + "/far/configs.txt").read().splitlines() if "dead" not in l)
log = open(D + "/server.log", "a")


def boot():
    p = subprocess.Popen([D + "/rah-dev", "serve"], env={**os.environ, "RAH_DATA": D + "/data", "RAH_PORT": P}, stdout=log, stderr=log)
    for _ in range(80):
        try:
            st()
            return p
        except OSError:
            time.sleep(.25)
    sys.exit("the development server does not start")


def http(path,b=None):
    r=urllib.request.Request(f'http://127.0.0.1:{P}{path}',json.dumps(b).encode() if b else None,{'X-Rah':'1','Content-Type':'application/json'} if b else {})
    return json.load(urllib.request.urlopen(r,timeout=60))
def st(): return http('/api/state')
def do(c,**k): return http('/api/do',{'do':c,**k})
bad=[]
def show(n,ok,more=''):
    print('PASS' if ok else 'FAIL',n,more,flush=True)
    if not ok: bad.append(n)
def until(f,s=60):
    t=time.time()
    while time.time()-t<s:
        x=st()
        if f(x): return x
        time.sleep(.3)
def get(proxy,url='https://www.gstatic.com/generate_204'):
    return subprocess.run(['curl','-s','-o','/dev/null','-m','12','-w','%{http_code} %{http_connect}','-x',proxy,url],capture_output=True,text=True).stdout
def listens(ip,port):
    try: socket.create_connection((ip,port),2).close(); return True
    except OSError: return False
sysproxy=lambda: subprocess.run(['scutil','--proxy'],capture_output=True,text=True).stdout
before=sysproxy(); p=boot()
try:
    s=st(); show('starts as VPN',s['mode']=='vpn' and s['door']=={'http':False,'ip':'127.0.0.1','port':21080,'locked':False,'shared':False},s['door'])
    show('a mode that does not exist is refused','error' in do('mode',text='x'))
    do('setdoor',door={'port':21555})
    for n,d in (('port 80',{'port':80}),('port 70000',{'port':70000}),('name without password',{'port':21555,'user':'a'}),('a colon in the name',{'port':21555,'user':'a:b','pass':'c'})):
        r=do('setdoor',door=d); show('refused: '+n,'error' in r,r.get('error'))
    x=socket.socket(); x.bind(('127.0.0.1',21556)); x.listen(); r=do('setdoor',door={'port':21556}); show('a taken port is reported','error' in r,r.get('error')); 
    y=socket.socket(); y.bind(('0.0.0.0',21558)); y.listen(); r=do('setdoor',door={'port':21558}); show('also one taken on all addresses','error' in r,r.get('error')); y.close()
    do('mode',text='system'); do('add',text=links); do('connect'); do('mode',text='proxy'); r=do('setdoor',door={'port':21555,'user':'a','pass':'b'}); show('a password set while it connects is kept','error' not in r and st()['door']['locked'],r.get('error')); do('setdoor',door={'port':21555})
    s=until(lambda s:s['phase']=='on'); show('connects as proxy',s and s['covers']=='proxy' and s['door']['port']==21555,s and s['covers'])
    show('socks5',get('socks5h://127.0.0.1:21555').startswith('204'))
    show('system proxy untouched',sysproxy()==before)
    r=do('setdoor',door={'http':True,'port':21555,'user':'behrang','pass':'s3cret pass'}); s=until(lambda s:s['phase']=='on' and s['door']['locked']); time.sleep(3); s=until(lambda s:s['phase']=='on')
    a='http://behrang:s3cret%20pass@127.0.0.1:21555'
    show('http with password',get(a).startswith('204'),get(a)); g=get('http://127.0.0.1:21555'); show('http without is refused',not g.startswith('204'),g); g=get('http://behrang:no@127.0.0.1:21555'); show('http with a wrong one is refused',not g.startswith('204'),g)
    do('setdoor',door={'port':21555,'user':'behrang','pass':'s3cret pass'}); time.sleep(3); until(lambda s:s['phase']=='on')
    b='socks5h://behrang:s3cret%20pass@127.0.0.1:21555'
    show('socks with password',get(b).startswith('204')); show('socks without is refused',not get('socks5h://127.0.0.1:21555').startswith('204')); show('socks wrong is refused',not get('socks5h://behrang:x@127.0.0.1:21555').startswith('204')); show('http by the socks port without password is refused',not get('http://127.0.0.1:21555').startswith('204'))
    ports=[l.split()[8].split(':')[-1] for l in subprocess.run(['lsof','-nP','-a','-p',str(p.pid),'-iTCP','-sTCP:LISTEN'],capture_output=True,text=True).stdout.splitlines()[1:]]
    own=[q for q in ports if q not in (P,'21555')]; show("the app's own port refuses strangers",own and all(not get(f'socks5h://127.0.0.1:{q}').startswith('204') and not get(f'http://127.0.0.1:{q}').startswith('204') for q in own),own)
    r=do('door'); show('the form gets the password, the state does not',r['door']['pass']=='s3cret pass' and 's3cret' not in json.dumps(st()))
    do('setdoor',door={'share':True,'port':21555}); time.sleep(3); s=until(lambda s:s['phase']=='on'); here=s['door']['ip']; show('for other devices as well as here',s['door']['shared'] and here!='127.0.0.1' and all(get(f'socks5h://{i}:21555').startswith('204') for i in(here,'127.0.0.1')))
    z=socket.socket(); z.bind(('127.0.0.1',0)); z.listen(); z.settimeout(6); inner=z.getsockname()[1]
    for t in ('127.0.0.1','localhost','0.0.0.0'): get(f'socks5h://{here}:21555',f'http://{t}:{inner}/')
    try: z.accept(); inside=False
    except OSError: inside=True
    show('other devices do not reach what listens here for this computer alone',inside); z.close()
    do('setdoor',door={'port':21555}); time.sleep(3); until(lambda s:s['phase']=='on'); show('and closed to them again',not listens(here,21555) and listens('127.0.0.1',21555)); do('setdoor',door={'share':True,'port':21555}); time.sleep(2)
    p.terminate(); p.wait(); p=boot(); do('connect'); s=until(lambda s:s['phase']=='on',40); show('the same after a restart',s and s['mode']=='proxy' and s['covers']=='proxy' and s['door']['shared'])
    do('mode',text='system'); time.sleep(2); s=until(lambda s:s['phase']=='on' and s['covers']=='browsers'); show('to system: old port gone, no loss',s and not listens(here,21555) and not listens('127.0.0.1',21555))
    do('setdoor',door={'port':21557}); x2=socket.socket(); x2.bind(('127.0.0.1',21557)); x2.listen(); do('mode',text='proxy'); s=until(lambda s:s['note'] and s['phase']=='off',30); show('a port taken later is named, no other used',s and '21557' in s['note']['text'] and s['note']['do']=='door',s and s['note'])
    x2.close(); do('retry'); s=until(lambda s:s['phase']=='on'); show('and works once it is free',s and get('socks5h://127.0.0.1:21557').startswith('204'))
    do('disconnect'); until(lambda s:s['phase']=='off'); time.sleep(1); show('off: nothing listens',not listens('127.0.0.1',21557))
    txt=open(D+'/data/rah.log').read(); show('log keeps name and password out',not any(w in txt for w in('behrang','s3cret')))
    r=do('ownnames'); show('own names answer','error' not in r,st()['ownDns'])
finally:
    p.terminate(); p.wait(); far.kill()
L=open(D+'/server.log').read(); print('races',L.count('DATA RACE'),'ours',sum(k in L for k in('engine/door.go', 'lookAtNames'))); print('FAILED '+'; '.join(bad) if bad else 'all passed',D)
if bad: print('\n'.join(l[:170] for l in open(D+'/data/rah.log').read().splitlines()[-25:]))
sys.exit(bool(bad))
