import type { BrowserProfile, BrowserProxy } from './modules/browser/types'

export function assignedProxyAddress(profile: BrowserProfile, proxy?: BrowserProxy): string {
  if (proxy?.lastIPHealthJson) {
    try {const health=JSON.parse(proxy.lastIPHealthJson);if(health.ok&&typeof health.ip==='string'&&health.ip.trim())return health.ip.trim()}catch{}
  }
  if (proxy?.displayHost?.trim()) return proxy.displayHost.trim()
  try {
    const url=new URL(proxy?.proxyConfig || profile.proxyConfig || '')
    // Nowhere's loopback listener is an implementation detail, not its assigned IP.
    if(proxy?.groupName?.startsWith('Nowhere / ') || (!proxy && url.username==='ant-vector'))return '代理 IP 待同步'
    return url.hostname.replace(/^\[|\]$/g,'') || '未分配代理'
  } catch {return '未分配代理'}
}
