//go:build !windows

package backend

import "fmt"

func (a *App) controlLaunchPortableUpdate(pending UpdatePendingInfo) error {
	return fmt.Errorf("管理版便携更新暂只支持 Windows")
}
func (a *App) ControlUpdateInstallResult() map[string]any { return nil }
