import { useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { Button,toast } from './shared/components';

export function GenerateFingerprintButton({args,onChange,coreId}:{args:string[];onChange:(value:string[])=>void;coreId:string}) {
 const [busy,setBusy]=useState(false);
 const generate=async()=>{setBusy(true);try{const next=await (window as any).go.main.App.ControlGenerateFingerprintForCore(args,coreId);onChange(next);toast.success('已生成新指纹；语言和时区已保留，保存后生效')}catch(e){toast.error(String(e))}finally{setBusy(false)}};
 if(coreId==='chrome-official')return <span className="text-xs text-[var(--color-text-muted)]">官方兼容模式：使用真实系统与硬件信息</span>;
 return <Button type="button" size="sm" loading={busy} onClick={()=>void generate()} title="生成不重复的新种子，随机常见屏幕分辨率与显卡、CPU；保留已配置的语言和时区，保存后生效"><RefreshCw className="w-4 h-4"/>一键生成指纹</Button>;
}
