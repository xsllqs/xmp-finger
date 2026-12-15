import { CheckCircle2, Download, ExternalLink, FolderOpen } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Alert, Button, ConfirmModal, FormItem, Modal, Progress, Select, toast } from '../../shared/components'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { useLayoutStore } from '../../store/layoutStore'
import {
  applyAppUpdate,
  checkAppUpdateVersion,
  downloadAppUpdateWithChannel,
  getDownloadedAppUpdate,
  openUpdatePackageLocation,
} from './api'
import type { AppDownloadedUpdate, AppUpdateInfo, UpdateProgress } from './types'
import { resolveUpdateError } from './updateErrors'
import {
  loadUpdateChannel,
  loadUpdateProxySelection,
  normalizeUpdateVersion,
  saveUpdateChannel,
  saveUpdateProxySelection,
  type UpdateChannel,
} from './updatePrefs'

interface UpdateCheckModalProps {
  open: boolean
  onClose: () => void
  currentVersion: string
}

export function UpdateCheckModal({ open, onClose, currentVersion }: UpdateCheckModalProps) {
  const setAppUpdateAvailable = useLayoutStore((state) => state.setAppUpdateAvailable)
  const [installFailure,setInstallFailure]=useState('')
  const [autoInstallSupported,setAutoInstallSupported]=useState(true)
  useEffect(()=>{const app=(window as any).go?.main?.App;if(app?.GetAppConfig)void app.GetAppConfig().then((config:any)=>setAutoInstallSupported(config?.updateAutoInstall!==false)).catch(()=>{})},[])

  useEffect(()=>{if(open)void (window as any).go.main.App.ControlUpdateInstallResult().then((r:any)=>{setInstallFailure(r?.ok===false ? String(r.message || '上次更新失败，可重新安装；备份保留在更新目录') : '')}).catch(()=>{})},[open])
  const [info, setInfo] = useState<AppUpdateInfo | null>(null)
  const [checking, setChecking] = useState(false)
  const [downloading, setDownloading] = useState(false)
  const [installing, setInstalling] = useState(false)
  const [progress, setProgress] = useState<UpdateProgress | null>(null)
  const [confirmInstall, setConfirmInstall] = useState(false)
  // 更新流量只选择系统代理或直连，记住用户上次选择。
  const [savedSelection] = useState(() => loadUpdateProxySelection())
  const [channel, setChannel] = useState<UpdateChannel>(() => loadUpdateChannel())
  // 空字符串表示跟随通道内的最新版本，非空表示用户指定了具体版本。
  const [checkVersion, setCheckVersion] = useState('')
  const [proxyMode, setProxyMode] = useState<'system' | 'direct'>(savedSelection?.mode === 'direct' ? 'direct' : 'system')
  const [downloaded, setDownloaded] = useState<AppDownloadedUpdate | null>(null)
  // 下载完成后自动进入安装确认；用户中途关掉弹窗则不打扰。
  const autoInstallRef = useRef(false)
  const openRef = useRef(open)
  const checkSequenceRef = useRef(0)

  useEffect(() => {
    openRef.current = open
    checkSequenceRef.current += 1
    setChecking(false)
    setInfo(null)
  }, [open])

  useEffect(() => {
    saveUpdateProxySelection({ mode: proxyMode, proxyId: '', customProxy: '' })
  }, [proxyMode])

  useEffect(() => {
    saveUpdateChannel(channel)
  }, [channel])

  const resolveProxySelection = () => ({ proxyConfig: proxyMode === 'direct' ? 'direct://' : 'system://', proxyID: '' })

  const runCheck = async () => {
    if (checking || downloading || installing) return
    const sequence = ++checkSequenceRef.current
    const selection = resolveProxySelection()
    setChecking(true)
    try {
      const result = await checkAppUpdateVersion(selection.proxyConfig, selection.proxyID, channel, checkVersion)
      if (sequence !== checkSequenceRef.current) return
      setInfo(result)
      setAppUpdateAvailable(result.ok && result.updateAvailable)
      if (!result.ok && checkVersion !== '') {
        // 指定版本不存在时退回“最新版本”，避免下拉卡在一个查不到的版本上。
        setCheckVersion('')
      }
      if (result.ok && result.updateAvailable) {
        toast.success(`发现新版本 v${result.latestVersion}`)
      }
    } catch (error: any) {
      if (sequence !== checkSequenceRef.current) return
      setInfo({
        ok: false,
        currentVersion,
        latestVersion: '',
        updateAvailable: false,
        releaseUrl: '',
        notesUrl: '',
        force: false,
        assets: {},
        error: resolveUpdateError(error, '检查更新失败'),
      })
      // 检查失败时保留上次的红点状态：失败不等于没有新版本。
      toast.error(resolveUpdateError(error, '检查更新失败'))
    } finally {
      if (sequence === checkSequenceRef.current) setChecking(false)
    }
  }

  useEffect(() => {
    if (!open) return
    void getDownloadedAppUpdate()
      .then(setDownloaded)
      .catch(() => setDownloaded(null))
  }, [open])

  useEffect(() => {
    const off = EventsOn('app:update:progress', (payload: UpdateProgress) => {
      if (!payload) return
      setProgress(payload)
      if (payload.phase === 'done' || payload.phase === 'error') {
        setDownloading(false)
        if (payload.phase === 'error') {
          autoInstallRef.current = false
          toast.error(payload.message || '更新下载失败')
        } else {
          void getDownloadedAppUpdate()
            .then(setDownloaded)
            .catch(() => setDownloaded(null))
          if (autoInstallRef.current) {
            autoInstallRef.current = false
            if (openRef.current) setConfirmInstall(true)
          }
        }
      }
    })
    return () => off()
  }, [])

  const startDownload = async (autoInstall: boolean) => {
    if (downloading || installing) return
    if (!updateAvailable) {
      toast.error('当前没有可下载的更新')
      return
    }
    const selection = resolveProxySelection()
    const { proxyConfig, proxyID } = selection

    autoInstallRef.current = autoInstall
    setDownloading(true)
    setProgress({
      phase: 'resolving',
      progress: 0,
      message: proxyMode === 'system' ? '准备下载（系统代理）' : '准备下载（直连）',
    })
    try {
      // 显式传版本：用户可能在下拉里选了非最新版本，后端按版本精确解析资产。
      const started = await downloadAppUpdateWithChannel(info.latestVersion, '', proxyConfig, proxyID, channel)
      if (!started) {
        autoInstallRef.current = false
        toast.error('当前环境不支持应用内更新')
        setDownloading(false)
      }
    } catch (error: any) {
      autoInstallRef.current = false
      toast.error(resolveUpdateError(error, '启动下载失败'))
      setDownloading(false)
    }
  }

  const handlePrimaryAction = async () => {
    if (downloading || installing) return
    if (!autoInstallSupported) {
      if (canInstallDownloaded) { await handleOpenLocation(); return }
      void startDownload(false)
      return
    }
    // 本地已有可安装的包（版本匹配或当前检查失败），直接进入安装确认。
    if (canInstallDownloaded) {
      setConfirmInstall(true)
      return
    }
    void startDownload(true)
  }

  const handleDownloadOnly = () => {
    void startDownload(false)
  }

  const handleOpenLocation = async () => {
    try {
      const opened = await openUpdatePackageLocation()
      if (!opened) {
        toast.error('当前环境不支持打开文件位置')
      }
    } catch (error: any) {
      toast.error(resolveUpdateError(error, '打开文件位置失败'))
    }
  }

  const handleInstall = async () => {
    if (installing) return
    setInstalling(true)
    try {
      const started = await applyAppUpdate(downloaded?.version || info?.latestVersion || '', '')
      if (!started) {
        toast.error('当前环境不支持自动安装')
        return
      }
      toast.success('正在启动安装进度窗口，即将结束当前客户端')
      // The verified installer owns process termination; no second quit confirmation.
    } catch (error: any) {
      toast.error(resolveUpdateError(error, '准备安装失败'))
      // 安装包可能已被清理，重新读取一次状态，避免按钮继续停在可安装状态。
      void getDownloadedAppUpdate()
        .then(setDownloaded)
        .catch(() => setDownloaded(null))
    } finally {
      setInstalling(false)
    }
  }

  const updateAvailable = info?.ok === true && info.updateAvailable
  // 本地已下载的包就是当前最新版本时，直接给安装入口，避免重新下载。
  const downloadedMatchesLatest =
    !!downloaded &&
    !!info?.latestVersion &&
    normalizeUpdateVersion(downloaded.version) === normalizeUpdateVersion(info.latestVersion)
  // 检查失败时也允许安装已下载的包（版本由后端再次校验）；检查成功但已有更新版本时，要求版本匹配。
  const canInstallDownloaded = !!downloaded && (!info?.ok || (updateAvailable && downloadedMatchesLatest))
  const canDownloadAndInstall = updateAvailable || canInstallDownloaded
  const versionLabel = currentVersion || info?.currentVersion || '未知'
  const latestVersionLabel = info?.latestVersion
    ? `v${info.latestVersion}`
    : checking
      ? '检查中…'
      : '—'
  const statusLabel = checking
    ? '检查中'
    : updateAvailable
      ? '有可用更新'
      : info?.ok
        ? '已是最新'
        : info
          ? '检查失败'
          : '未检查'
  const statusTone = checking
    ? 'bg-[var(--color-accent-muted)] text-[var(--color-accent)]'
    : updateAvailable
      ? 'bg-[var(--color-warning)]/15 text-[var(--color-warning)]'
      : info?.ok
        ? 'bg-[var(--color-success)]/15 text-[var(--color-success)]'
        : info
          ? 'bg-[var(--color-error)]/15 text-[var(--color-error)]'
          : 'bg-[var(--color-bg-surface)] text-[var(--color-text-muted)]'

  return (
    <>
      <Modal
        open={open}
        onClose={onClose}
        title="检测更新"
        width="560px"
        footer={
          <>
            <Button variant="secondary" onClick={onClose}>关闭</Button>
            <Button variant="secondary" onClick={() => { void runCheck() }} loading={checking} disabled={downloading || installing}>检查更新</Button>
            <Button
              onClick={() => { void handlePrimaryAction() }}
              loading={downloading || installing}
              disabled={!canDownloadAndInstall || checking}
            >
              <Download className="h-4 w-4" />
              {autoInstallSupported ? (canInstallDownloaded ? '退出并安装' : '下载并且安装') : (canInstallDownloaded ? '打开安装包位置' : '下载更新包')}
            </Button>
            <Button
              variant="ghost"
              disabled={!info?.releaseUrl}
              onClick={() => {
                if (info?.releaseUrl) window.open(info.releaseUrl, '_blank', 'noopener,noreferrer')
              }}
            >
              打开下载门户
              <ExternalLink className="h-3.5 w-3.5" />
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          {installFailure && <Alert type="error" title="上次安装失败" message={installFailure}/>}
          {!autoInstallSupported ? <p className="text-sm text-[var(--color-text-muted)]">macOS 更新包下载完成后，退出客户端，将新版应用替换到 Applications。用户数据保存在独立目录。</p> : null}
          <div className="rounded-lg border border-[var(--color-border-muted)] bg-[var(--color-bg-muted)] p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-5">
                <div>
                  <p className="text-xs text-[var(--color-text-muted)]">当前版本</p>
                  <p className="mt-1 text-lg font-semibold text-[var(--color-text-primary)]">
                    v{versionLabel}
                  </p>
                </div>
                <div className="h-9 w-px bg-[var(--color-border-muted)]" />
                <div>
                  <p className="text-xs text-[var(--color-text-muted)]">最新版本</p>
                  <p className={`mt-1 text-lg font-semibold ${updateAvailable ? 'text-[var(--color-warning)]' : 'text-[var(--color-text-primary)]'}`}>
                    {latestVersionLabel}
                  </p>
                </div>
              </div>
              <span className={`rounded-full px-2.5 py-1 text-xs font-medium ${statusTone}`}>
                {statusLabel}
              </span>
            </div>
          </div>

          <div className="space-y-3 rounded-lg border border-[var(--color-border-muted)] p-3">
            <FormItem label="更新通道" hint="正式版只更新稳定发布；预览版会包含标记为预发布的版本">
              <Select
                value={channel}
                disabled={checking || downloading || installing}
                onChange={(event) => {
                  setChannel(event.target.value as UpdateChannel)
                  setCheckVersion('')
                  setInfo(null)
                }}
                options={[
                  { value: 'stable', label: '正式版' },
                  { value: 'preview', label: '预览版' },
                ]}
              />
            </FormItem>
            {info?.ok && (info.versions?.length ?? 0) > 0 ? (
              <FormItem label="版本" hint="只列出高于当前版本的最新两个版本">
                <Select
                  value={checkVersion || info.latestVersion}
                  disabled={checking || downloading || installing}
                  onChange={(event) => { setCheckVersion(event.target.value); setInfo(null) }}
                  options={(info.versions || []).map((version) => ({ value: version, label: `v${version}` }))}
                />
              </FormItem>
            ) : null}
            <FormItem label="更新网络" hint="检查版本和下载安装包共用此设置，不影响实例浏览器代理。">
              <Select
                value={proxyMode}
                disabled={checking || downloading || installing}
                onChange={(event) => { setProxyMode(event.target.value as 'system' | 'direct'); setInfo(null); setProgress(null) }}
                options={[
                  { value: 'system', label: '使用宿主机系统代理' },
                  { value: 'direct', label: '直连下载' },
                ]}
              />
            </FormItem>
            <p className="text-xs text-[var(--color-text-muted)]">{proxyMode === 'system' ? '使用 Windows 当前系统代理及排除列表；未启用系统代理时直连。' : '不使用系统代理、环境变量代理或实例代理。'}</p>
          </div>

          {!info && !checking ? <p className="text-sm text-[var(--color-text-muted)]">先选择更新网络，再点击“检查更新”。</p> : null}
          {info && !info.ok ? (
            <Alert
              type="error"
              title="查不到最新版本信息"
              message={
                <div className="space-y-1">
                  <p>
                    {info.error.includes('预览版本')
                      ? '预览通道当前没有可用的预览版本，可切换回正式版。'
                      : '无法连接 XMP 更新服务，请检查网络，或切换系统代理 / 直连后重试。'}
                  </p>
                  {info.error ? (
                    <p className="break-all text-xs text-[var(--color-text-muted)]">{info.error}</p>
                  ) : null}
                </div>
              }
            />
          ) : null}

          {canInstallDownloaded && downloaded ? (
            <div className="flex items-center gap-3 rounded-lg border border-[var(--color-success)]/30 bg-[var(--color-success)]/10 px-3 py-2">
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <CheckCircle2 className="h-4 w-4 shrink-0 text-[var(--color-success)]" />
                <span className="shrink-0 text-sm text-[var(--color-text-primary)]">已下载 v{downloaded.version}</span>
                <span className="truncate text-xs text-[var(--color-text-muted)]" title={downloaded.installerPath}>
                  {downloaded.installerPath}
                </span>
              </div>
              <Button
                size="sm"
                variant="ghost"
                className="shrink-0"
                onClick={() => { void handleOpenLocation() }}
              >
                <FolderOpen className="h-3.5 w-3.5" />
                打开地址
              </Button>
            </div>
          ) : downloading || progress?.phase === 'error' ? (
            <div className="rounded-lg border border-[var(--color-border-muted)] px-3 py-2">
              <Progress
                percent={progress?.progress ?? 0}
                status={progress?.phase === 'error' ? 'error' : 'normal'}
                size="sm"
              />
              <p className="mt-1 text-xs text-[var(--color-text-muted)]">{progress?.message || '准备下载…'}</p>
            </div>
          ) : updateAvailable ? (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--color-border-muted)] px-3 py-2">
              <span className="text-xs text-[var(--color-text-muted)]">尚未下载</span>
              <Button size="sm" variant="secondary" onClick={handleDownloadOnly} loading={downloading}>
                下载
              </Button>
            </div>
          ) : null}
        </div>
      </Modal>

      <ConfirmModal
        open={confirmInstall}
        title="退出并安装更新"
        content="更新程序将结束当前客户端及同目录的内核进程，显示备份、安装及校验进度，完成后自动启动新版本。请先保存进行中的操作。"
        confirmText="退出并安装"
        onClose={() => setConfirmInstall(false)}
        onConfirm={() => { void handleInstall() }}
      />
    </>
  )
}
