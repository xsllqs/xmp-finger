import { useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import './ant-control.css';

type ControlAPI = {
 ControlLogin: (username:string,password:string)=>Promise<{username:string}>;
 ControlWorkspaceIdentity: ()=>Promise<{username:string}|null>;
 ControlHasSession: ()=>Promise<boolean>;
 ControlStatus: ()=>Promise<{username:string}>;
 ControlSyncProxies: ()=>Promise<void>;
 ControlLogout: ()=>Promise<void>;
 ControlServerURL: ()=>Promise<string>;
};
const backend=():ControlAPI => (window as any).go.main.App;

export function AntControlGate({children}:{children:ReactNode}) {
 const [identity,setIdentity]=useState<{username:string}|null>(null);
 const [error,setError]=useState('');
 const [busy,setBusy]=useState(false);
 const [serverURL,setServerURL]=useState('');
 const generation=useRef(0);
 const checking=useRef(false);
 useEffect(()=>{
  let stopped=false;
  void backend().ControlServerURL().then(url=>{if(!stopped)setServerURL(url)}).catch(()=>{});
  const check=async()=>{if(stopped||checking.current)return;checking.current=true;const version=generation.current;try{const u=await backend().ControlStatus();if(!stopped&&version===generation.current){setIdentity(u);setError('')}}catch(e){let cached=null;try{cached=await backend().ControlWorkspaceIdentity()}catch{}if(!stopped&&version===generation.current){if(cached)setIdentity(cached);setError(String(e))}}finally{checking.current=false}};
  if(!busy)void check();const timer=setInterval(()=>{if(!busy)void check()},15000);
  const warn=(event:Event)=>setError(String((event as CustomEvent).detail));window.addEventListener('ant-control:connection-warning',warn);
  const off=(window as any).runtime?.EventsOn?.('control:locked',(message:string)=>{setError(message)});
  const connectionOff=(window as any).runtime?.EventsOn?.('control:connection-warning',(message:string)=>setError(message));
  const screenOff=(window as any).runtime?.EventsOn?.('control:screen-error',(message:string)=>setError(message));
  return()=>{window.removeEventListener('ant-control:connection-warning',warn);stopped=true;clearInterval(timer);if(typeof off==='function')off();if(typeof screenOff==='function')screenOff();if(typeof connectionOff==='function')connectionOff()};
 },[busy]);
 const login=async(e:FormEvent<HTMLFormElement>)=>{
  e.preventDefault();generation.current++;setBusy(true);setError('');
  const form=e.currentTarget;const data=new FormData(form);
  try {const u=await backend().ControlLogin(String(data.get('username')),String(data.get('password')));form.reset();setIdentity(u)}catch(e){setError(String(e))}finally{generation.current++;setBusy(false)}
 };
 if(!identity)return <div className="ant-control-screen"><form className="ant-control-card" onSubmit={login}><div className="ant-control-brand">◈ Ant-Browser</div><h1>登录工作空间</h1><p>使用管理员分配的账号，登录后开始管理浏览器。</p><label>用户名<input name="username" required autoComplete="username" disabled={busy}/></label><label>密码<input name="password" required type="password" autoComplete="current-password" disabled={busy}/></label><p className="ant-control-error" role="alert">{error}</p><button disabled={busy} type="submit">{busy?'正在验证授权…':'登录'}</button><div className="ant-control-endpoint">认证服务 · {serverURL||'正在读取配置'}</div></form></div>;
 return <><div className="ant-control-session"><span>Ant Control · {identity.username}</span><button onClick={async()=>{try{await backend().ControlSyncProxies();setError('代理已同步')}catch(e){setError(String(e))}}}>同步授权代理</button><button onClick={async()=>{generation.current++;setBusy(true);try{await backend().ControlLogout();setError('')}catch(e){setError(String(e))}finally{generation.current++;setIdentity(null);setBusy(false)}}}>退出账号</button><span role="status">{error}</span>{error&&<button onClick={async()=>{setError('正在重新连接…');try{const u=await backend().ControlStatus();await backend().ControlSyncProxies();setIdentity(u);setError('连接已恢复，代理已同步')}catch(e){setError(String(e))}}}>重新连接</button>}</div>{children}</>;
}
