import { useCallback, useEffect, useState } from 'react';
import type { BrowserProxy } from './modules/browser/types';
import type { SpeedResult } from './modules/browser/components/ProxyPickerModal.helpers';
import { Button, Modal } from './shared/components';

const api=()=> (window as any).go.main.App;
const manual=(p:BrowserProxy)=>p.proxyId.startsWith('ant-local-');
const emptyForm={id:'',name:'',host:'',port:1080,username:'',password:''};
function connection(proxy:BrowserProxy) {
 if(proxy.groupName?.startsWith('Nowhere / '))return {protocol:'NOWHERE',address:'Nowhere 加密接入'};
 try {const u=new URL(proxy.proxyConfig);return {protocol:u.protocol.slice(0,-1).toUpperCase(),address:u.host}}
 catch{return {protocol:'代理',address:'由后台管理'}}
}

function Resources({onSelect,currentProxyId}:{onSelect?:(proxy:BrowserProxy)=>void;currentProxyId?:string}) {
 const [items,setItems]=useState<BrowserProxy[]>([]);
 const [query,setQuery]=useState('');
 const [error,setError]=useState('');
 const [busy,setBusy]=useState(false);
 const [form,setForm]=useState({...emptyForm});
 const [editing,setEditing]=useState(false);
 const [formError,setFormError]=useState('');
 const [saving,setSaving]=useState(false);
 const [deleting,setDeleting]=useState<BrowserProxy>();
 const [removing,setRemoving]=useState(false);
 const edit=(p?:BrowserProxy)=>{
  setFormError('');setForm({...emptyForm});
  if(p){const u=new URL(p.proxyConfig);setForm({id:p.proxyId,name:p.proxyName,host:u.hostname.replace(/^\[|\]$/g,''),port:Number(u.port),username:decodeURIComponent(u.username),password:decodeURIComponent(u.password)})}
  setEditing(true);
 };
 const save=async()=>{setSaving(true);setFormError('');try{await api().ControlSaveLocalSocks5(form);await load();setEditing(false)}catch(e){setFormError(String(e))}finally{setSaving(false)}};
 const remove=async()=>{if(!deleting)return;setRemoving(true);setError('');try{await api().ControlDeleteLocalSocks5(deleting.proxyId);await load();setDeleting(undefined)}catch(e){setError(String(e))}finally{setRemoving(false)}};
 const load=useCallback(async()=>{setItems((await api().BrowserProxyList())||[])},[]);
 useEffect(()=>{
  let active=true;
  const refresh=()=>{if(active)void load().catch(e=>setError(String(e)))};
  refresh();const off=(window as any).runtime?.EventsOn?.('control:proxies',refresh);
  return()=>{active=false;if(typeof off==='function')off()};
 },[load]);
 const sync=async()=>{setBusy(true);setError('');try{await api().ControlSyncProxies();await load()}catch(e){setError(String(e))}finally{setBusy(false)}};
 const visible=items.filter(p=>(p.proxyName+' '+p.groupName+' '+connection(p).address).toLowerCase().includes(query.toLowerCase()));
 return <div className="space-y-5">
  <div className="flex flex-wrap justify-between gap-3 items-center"><div><h2 className="text-lg font-semibold">代理资源</h2><p className="text-sm text-[var(--color-text-muted)] mt-1">后台资源每 15 秒同步；手动 SOCKS5 按账号保存在本机。</p></div><div className="flex gap-2"><Button variant="secondary" loading={busy} onClick={()=>void sync()}>同步后台资源</Button><Button onClick={()=>edit()}>添加 SOCKS5</Button></div></div>
  <input aria-label="搜索已分配代理" placeholder="搜索名称、分组或地址" value={query} onChange={e=>setQuery(e.target.value)} className="w-full rounded-md px-3 py-2 border border-[var(--color-border-default)] bg-[var(--color-bg-input)] text-sm"/>
  {error&&<p role="alert" className="text-sm text-red-500">{error}</p>}
  <div className="border border-[var(--color-border-default)] rounded-lg overflow-auto"><table className="w-full text-left text-sm"><thead className="bg-[var(--color-bg-muted)]"><tr>{['节点名称','协议','连接地址','分组','操作'].map(x=><th key={x} className="px-4 py-3 font-medium whitespace-nowrap">{x}</th>)}</tr></thead><tbody>{visible.map(p=>{const info=connection(p);return <tr key={p.proxyId} className="border-t border-[var(--color-border-default)]"><td className="px-4 py-4 font-medium">{p.proxyName}</td><td className="px-4 py-4">{info.protocol}</td><td className="px-4 py-4">{info.address}</td><td className="px-4 py-4">{p.groupName}</td><td className="px-4 py-4"><div className="flex gap-2 items-center">{onSelect?<Button size="sm" variant={currentProxyId===p.proxyId?'secondary':'primary'} onClick={()=>onSelect(p)}>{currentProxyId===p.proxyId?'已选择':'选择'}</Button>:<span className="text-[var(--color-text-muted)]">{manual(p)?'本机':'后台管理'}</span>}{manual(p)&&<><Button size="sm" variant="secondary" onClick={()=>edit(p)}>编辑</Button><Button size="sm" variant="secondary" onClick={()=>setDeleting(p)}>删除</Button></>}</div></td></tr>})}{!visible.length&&<tr><td colSpan={5} className="text-center px-4 py-12 text-[var(--color-text-muted)]">{items.length?'没有匹配的代理':'暂无代理，请添加手动 SOCKS5 或联系管理员分配资源。'}</td></tr>}</tbody></table></div>
  <Modal open={!!deleting} onClose={()=>{if(!removing)setDeleting(undefined)}} title="删除手动 SOCKS5" footer={<div className="flex justify-end gap-2"><Button variant="secondary" disabled={removing} onClick={()=>setDeleting(undefined)}>取消</Button><Button loading={removing} onClick={()=>void remove()}>删除</Button></div>}><p className="text-sm">删除“{deleting?.proxyName}”？已绑定实例下次启动前需重新选择代理。</p>{error&&<p role="alert" className="text-sm text-red-500 mt-3">{error}</p>}</Modal>
  <Modal open={editing} onClose={()=>{if(!saving)setEditing(false)}} title={form.id?'编辑手动 SOCKS5':'添加手动 SOCKS5'} footer={<div className="flex justify-end gap-2"><Button variant="secondary" disabled={saving} onClick={()=>setEditing(false)}>取消</Button><Button loading={saving} onClick={()=>void save()}>保存</Button></div>}>
   <form className="space-y-3" onSubmit={e=>{e.preventDefault();void save()}}>
    {(['name','host','port','username','password'] as const).map(key=><label key={key} className="block text-sm">{{name:'代理名称',host:'主机 / IP（支持 IPv6）',port:'端口',username:'用户名（可选）',password:'密码（可选）'}[key]}<input required={['name','host','port'].includes(key)} autoComplete="off" type={key==='password'?'password':key==='port'?'number':'text'} min={key==='port'?1:undefined} max={key==='port'?65535:undefined} value={form[key]} onChange={e=>setForm({...form,[key]:key==='port'?Number(e.target.value):e.target.value})} className="mt-1 w-full rounded-md px-3 py-2 border border-[var(--color-border-default)] bg-[var(--color-bg-input)]"/></label>)}
    <p className="text-xs text-[var(--color-text-muted)]">手动代理通过客户端内置 SOCKS5 连接，不上传到后台。用户名和密码须同时填写或同时留空。</p>
    {formError&&<p role="alert" className="text-sm text-red-500">{formError}</p>}
   </form>
  </Modal>
 </div>;
}

export function ProxyPoolPage(){return <div className="p-6"><Resources/></div>}

interface PickerProps {
 open:boolean;currentProxyId:string;title?:string;showVirtualGroups?:boolean;
 onSelect:(proxy:BrowserProxy)=>void;onClose:()=>void;
 onProxyListUpdated?:(proxies:BrowserProxy[])=>void;
 onProxyDeleted?:(deletedProxyId:string,nextProxies:BrowserProxy[])=>void;
 onProxyTested?:(proxyId:string,result:SpeedResult)=>void;
}
export function ProxyPickerModal({open,currentProxyId,title='选择代理',onSelect,onClose}:PickerProps){
 return <Modal open={open} onClose={onClose} title={title} width="900px">{open&&<Resources currentProxyId={currentProxyId} onSelect={proxy=>{onSelect(proxy);onClose()}}/>}</Modal>;
}
