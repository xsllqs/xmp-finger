import { useState,useRef,useEffect } from 'react';
import { Globe2 } from 'lucide-react';
import { Button,Modal } from './shared/components';

const zones=[['Pacific Standard Time','洛杉矶 · 太平洋时间'],['Eastern Standard Time','纽约 · 东部时间'],['Central Standard Time','芝加哥 · 中部时间'],['Mountain Standard Time','丹佛 · 山地时间'],['US Mountain Standard Time','凤凰城 · 亚利桑那时间'],['Alaskan Standard Time','安克雷奇 · 阿拉斯加时间'],['Hawaiian Standard Time','檀香山 · 夏威夷时间']];
type Result={ok:boolean;changed:string[];notes:string[];errors:string[];data?:{TimeZone:string;LocalTime:string;Languages:string[];GeoId:number;Culture:string;CanRestore:boolean;WebRtcLaunchEnabled:boolean;WebRtcPolicies:{Name:string;Machine?:string;User?:string}[];Ipv6Adapters:{Name:string;Ipv6Enabled:boolean}[]}};
export function USEnvironmentButton({collapsed}:{collapsed:boolean}) {
 const [open,setOpen]=useState(false);
 const [zone,setZone]=useState(()=>localStorage.getItem('ant-us-zone')||zones[0][0]);
 const [sync,setSync]=useState(true);
 const [busy,setBusy]=useState(false);
 const active=useRef(false);
 const [progress,setProgress]=useState('');
 useEffect(()=>{if(!busy)return;const timer=setInterval(()=>{void (window as any).go.main.App.ControlWindowsEnvironmentProgress().then((p:any)=>{if(p?.busy)setProgress(`${p.stage||'等待系统处理或管理员授权'} · 已等待 ${p.elapsedSeconds} 秒`)}).catch(()=>{})},1000);return()=>clearInterval(timer)},[busy]);
 const [status,setStatus]=useState<Result['data']>();
 const [result,setResult]=useState<Result>();
 const [error,setError]=useState('');
 const call=(action:string)=>(window as any).go.main.App.ControlWindowsEnvironment(action,zone,sync) as Promise<Result>;
 const inspect=async()=>{const r=await call('Inspect');if(!r.ok)throw new Error(r.errors.join('\n'));setStatus(r.data)};
 const show=()=>{setOpen(true);if(active.current)return;void run('Inspect')};
 const run=async(action:string)=>{
  if(active.current)return;active.current=true;setBusy(true);setProgress('正在读取或处理系统环境…');setError('');setResult(undefined);
  try{const r=await call(action);if(action==='Inspect'){if(!r.ok)throw new Error(r.errors.join('\n'));setStatus(r.data);return}setResult(r);if(action==='SwitchEnvironment'&&r.ok)localStorage.setItem('ant-us-zone',zone);await inspect()}
  catch(e){setError(String(e))}finally{active.current=false;setBusy(false)}
 };
 return <>
  <button type="button" onClick={show} title="美国环境" className={`flex items-center rounded-lg text-[var(--color-text-secondary)] hover:bg-[var(--color-accent-muted)] ${collapsed?'mx-auto h-10 w-10 justify-center':'gap-3 px-3 py-2.5 w-full'}`}><Globe2 className="h-[18px] w-[18px] shrink-0"/>{!collapsed&&<span className="text-sm font-medium">美国环境</span>}</button>
  <Modal open={open} onClose={()=>{if(!busy)setOpen(false)}} closable={!busy} title="Windows 美国环境" width="580px" footer={<div className="flex justify-between gap-2"><Button variant="secondary" disabled={busy||!status?.CanRestore} onClick={()=>void run('RestoreEnvironment')}>恢复切换前环境</Button><Button disabled={busy} loading={busy} onClick={()=>void run('SwitchEnvironment')}>一键切换美国环境</Button></div>}>
   <div className="space-y-4 text-sm">
    {status&&<div className="rounded-lg bg-[var(--color-bg-muted)] p-3 space-y-1"><p>Windows 时间：{status.LocalTime}</p><p>时区：{status.TimeZone}</p><p>地区：{status.GeoId===244?'美国':`GeoID ${status.GeoId}`} · 格式：{status.Culture}</p><p>首选语言：{status.Languages.join(', ')}</p><p>Ant-Browser WebRTC 防护：{status.WebRtcLaunchEnabled?'已启用':'未启用'}</p>{status.WebRtcPolicies?.map(p=><p key={p.Name}>{p.Name} WebRTC 策略：{p.Machine==='disable_non_proxied_udp'?'限制非代理 UDP':p.Machine?'已有其他策略':'未设置'}{p.User&&'（存在当前用户策略）'}</p>)}<p>物理网卡 IPv6：{status.Ipv6Adapters?.length?status.Ipv6Adapters.map(a=>`${a.Name}：${a.Ipv6Enabled?'开启':'禁用'}`).join('；'):'未读取到活动物理网卡'}</p></div>}
    <label className="block">目标美国时区<select value={zone} disabled={busy} onChange={e=>setZone(e.target.value)} className="mt-1 w-full rounded-md border border-[var(--color-border-default)] bg-[var(--color-bg-input)] px-3 py-2">{zones.map(([id,name])=><option key={id} value={id}>{name}</option>)}</select></label>
    <label className="flex gap-2 items-center"><input type="checkbox" checked={sync} disabled={busy} onChange={e=>setSync(e.target.checked)}/>同时校准 Windows 时间</label>
    <p className="text-[var(--color-text-muted)]">切换美国地区、英语优先和日期格式，关闭自动时区并设置所选美国时区。同时限制 WebRTC 非代理 UDP，禁用当前活动物理网卡 IPv6。保留现有输入法和显示语言，首次切换前备份所有修改，可恢复。</p>
    <p className="text-[var(--color-text-muted)]">需要时 Windows 会请求管理员授权。语言及浏览器策略可能需要重新登录系统或重启浏览器生效；校时及网络防护失败会单独提示。IPv6 修改作用于当前活动物理网卡；已运行实例需重新启动以应用 WebRTC 参数。此操作不会改变公网 IP。</p>
    {busy&&<p role="status">{progress}；操作设有超时限制。</p>}
    {error&&<p role="alert" className="text-red-500 whitespace-pre-wrap">{error}</p>}
    {result&&<div role="status" className="space-y-2"><p className={result.ok?'text-green-600':'text-amber-600'}>{result.ok?'操作已完成':'部分操作未完成，请查看结果'}</p>{result.changed.map((x,i)=><p key={`c${i}`}>{x}</p>)}{result.notes.map((x,i)=><p key={`n${i}`} className="text-[var(--color-text-muted)]">{x}</p>)}{result.errors.map((x,i)=><p key={`e${i}`} className="text-red-500">{x}</p>)}</div>}
   </div>
  </Modal>
 </>;
}
