// Expected control-transport failures are recoverable connection warnings.
// Other promise failures still go through the normal frontend error reporter.
export function isControlConnectionError(message: string): boolean {
  return /控制服务(?:不可达|连接(?:失败|超时)|域名解析失败|证书校验失败)/.test(message);
}
