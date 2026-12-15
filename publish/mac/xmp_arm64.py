import argparse,hashlib,json,os,platform,plistlib,shutil,subprocess,sys,tarfile,tempfile,urllib.request
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
LOCK=json.loads((ROOT/'publish/xmp-macos-arm64.lock.json').read_text(encoding='utf-8'))
CACHE=ROOT/'publish/cache/macos-arm64'
def run(*args):return subprocess.check_output([str(x) for x in args],text=True).strip()
def sha(path):
 h=hashlib.sha256()
 with Path(path).open('rb') as stream:
  for block in iter(lambda:stream.read(1024*1024),b''):h.update(block)
 return h.hexdigest()
def check_source():
 source=ROOT/'third_party/nowhere';manifest=json.loads((source/'source.json').read_text(encoding='utf-8'))
 digest=hashlib.sha256(json.dumps(manifest,sort_keys=True,separators=(',',':')).encode()).hexdigest()
 assert digest==LOCK['nowhere']['source_manifest_sha256'] and manifest['commit']==LOCK['nowhere']['commit'],'Nowhere manifest mismatch'
 for item in manifest['tree']:
  name=item['path']
  if item['type']!='blob' or not(name.startswith('src/') or name in ('Cargo.toml','Cargo.lock','LICENSE')):continue
  if name.lower().endswith(('.md','.txt','.rst')):continue
  if name.startswith('src/tests/'):continue
  data=(source/name).read_bytes();assert hashlib.sha1(b'blob '+str(len(data)).encode()+b'\0'+data).hexdigest()==item['sha'],'Nowhere source changed: '+name
 print('NOWHERE_SOURCE_VERIFIED',flush=True)
def check_core(core):
 info=plistlib.loads((core/'Contents/Info.plist').read_bytes())
 assert info['CFBundleExecutable']=='Fury' and info['CFBundleShortVersionString']==LOCK['fury']['chromium_version'],'Unexpected Fury runtime'
 executable=core/LOCK['fury']['executable'];assert 'arm64' in run('/usr/bin/lipo','-archs',executable).split(),'Wrong Fury architecture'
 return info
def prepare():
 check_source();CACHE.mkdir(parents=True,exist_ok=True);archive=CACHE/'fury-core-0.8.6-macos-arm64.tar.xz'
 if not archive.exists() or sha(archive)!=LOCK['fury']['sha256']:
  partial=archive.with_suffix('.part')
  req=urllib.request.Request(LOCK['fury']['url'],headers={'User-Agent':'XMP-macOS-builder'})
  with urllib.request.urlopen(req,timeout=60) as response,partial.open('wb') as target:
   shutil.copyfileobj(response,target,1024*1024)
  assert sha(partial)==LOCK['fury']['sha256'],'Fury archive checksum mismatch';partial.replace(archive)
 core=CACHE/'fury/Fury.app'
 if not core.exists():
  with tarfile.open(archive,'r:xz') as package:
   members=[item for item in package.getmembers() if not any(part.startswith('._') for part in Path(item.name).parts)]
   package.extractall(CACHE/'fury',members=members,filter='data')
 check_core(core);print('FURY_MACOS_ARM64_VERIFIED',flush=True)
def sign(path,identity):
 args=['/usr/bin/codesign','--force','--sign',identity]
 if identity!='-':args+=['--timestamp','--options','runtime']
 subprocess.check_call(args+[str(path)])
def assemble():
 prepare();apps=sorted((ROOT/'build/bin').glob('*.app'),key=lambda p:p.stat().st_mtime,reverse=True)
 assert apps,'Wails did not generate an application bundle';version=json.loads((ROOT/'wails.json').read_text(encoding='utf-8'))['info']['productVersion']
 staging=ROOT/'publish/staging';staging.mkdir(parents=True,exist_ok=True);work=Path(tempfile.mkdtemp(prefix='xmp-arm64-',dir=staging));app=work/LOCK['application_name']
 subprocess.check_call(['/usr/bin/ditto',str(apps[0]),str(app)])
 contents=app/'Contents';macos=contents/'MacOS';plist_path=contents/'Info.plist';info=plistlib.loads(plist_path.read_bytes());main=macos/info['CFBundleExecutable']
 assert 'arm64' in run('/usr/bin/lipo','-archs',main).split(),'Wrong GUI architecture'
 binary=ROOT/'third_party/nowhere/target/aarch64-apple-darwin/release/nowhere';assert binary.is_file(),'Nowhere build missing';assert 'arm64' in run('/usr/bin/lipo','-archs',binary).split()
 (macos/'bin').mkdir(exist_ok=True);shutil.copy2(binary,macos/'bin/nowhere');(macos/'bin/nowhere').chmod(0o755)
 core_dest=macos/'chrome/bundled/fury158/Fury.app';core_dest.parent.mkdir(parents=True);shutil.copytree(CACHE/'fury/Fury.app',core_dest,symlinks=True)
 core_info=check_core(core_dest);info['CFBundleName']='XMP Ant Browser';info['CFBundleIdentifier']='com.mobml.xmp-ant';info['XMPReleaseVersion']=version
 minimums=[info.get('LSMinimumSystemVersion','11.0'),core_info.get('LSMinimumSystemVersion','11.0'),'11.0'];info['LSMinimumSystemVersion']=max(minimums,key=lambda s:tuple(int(p) for p in s.split('.')))
 plist_path.write_bytes(plistlib.dumps(info))
 config=(ROOT/'publish/config.init.mac.yaml').read_text(encoding='utf-8').replace('  name: Ant Browser','  name: XMP Ant Browser',1);(macos/'config.yaml').write_text(config,encoding='utf-8')
 identity=os.environ.get('XMP_CODESIGN_IDENTITY','-');sign(macos/'bin/nowhere',identity);sign(main,identity);sign(app,identity)
 subprocess.check_call(['/usr/bin/codesign','--verify','--deep','--strict',str(app)])
 out=ROOT/'publish/output';out.mkdir(parents=True,exist_ok=True);archive=out/('Ant-Browser-macOS-arm64-'+version+'.zip')
 def make_zip():
  if archive.exists():archive.unlink()
  subprocess.check_call(['/usr/bin/ditto','-c','-k','--keepParent',str(app),str(archive)])
 make_zip();notary=os.environ.get('XMP_NOTARY_PROFILE','')
 if notary:
  assert identity!='-','Developer ID signing required for notarization'
  subprocess.check_call(['/usr/bin/xcrun','notarytool','submit',str(archive),'--keychain-profile',notary,'--wait']);subprocess.check_call(['/usr/bin/xcrun','stapler','staple',str(app)]);make_zip()
 verify_dir=work/'roundtrip';verify_dir.mkdir();subprocess.check_call(['/usr/bin/ditto','-x','-k',str(archive),str(verify_dir)]);subprocess.check_call(['/usr/bin/codesign','--verify','--deep','--strict',str(verify_dir/LOCK['application_name'])])
 metadata={'version':version,'platform':'darwin-arm64','url':'https://xmp-download.mobml.com/releases/'+archive.name,'size':archive.stat().st_size,'sha256':sha(archive),'fury_sha256':LOCK['fury']['sha256'],'nowhere_commit':LOCK['nowhere']['commit'],'signing':'ad-hoc' if identity=='-' else 'Developer ID','notarized':bool(notary)}
 (out/'client-release-darwin-arm64.json').write_text(json.dumps(metadata,indent=2)+'\n',encoding='utf-8')
 print('MACOS_ARM64_PACKAGE_READY',json.dumps(metadata),flush=True)
 if os.environ.get('GITHUB_ENV'):
  with open(os.environ['GITHUB_ENV'],'a',encoding='utf-8') as stream:stream.write('XMP_FURY_EXE='+str(core_dest/LOCK['fury']['executable'])+'\nXMP_NOWHERE_EXE='+str(macos/'bin/nowhere')+'\n')
if __name__=='__main__':
 parser=argparse.ArgumentParser();parser.add_argument('command',choices=['check-source','prepare','assemble']);args=parser.parse_args()
 if args.command=='check-source':check_source()
 else:
  assert sys.platform=='darwin' and platform.machine()=='arm64','Native Apple Silicon macOS runner required'
  {'prepare':prepare,'assemble':assemble}[args.command]()
