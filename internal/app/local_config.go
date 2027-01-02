package app

import (
	"errors"
	"os"
	"path/filepath"
)

func (a *App) saveLocalConfig(raw string) error {
	previous := a.cfgText
	a.cfgText = raw
	if _, err := a.configBytes(); err != nil {
		a.cfgText = previous
		return errors.New(tr("配置验证失败: ") + err.Error())
	}
	running := a.k != nil && a.k.RunningForChange()
	if running && !a.startKernel() {
		a.cfgText = previous
		return errors.New(a.notice)
	}
	if err := writeLocalConfig(a.cfgPath, []byte(a.cfgText)); err != nil {
		a.cfgText = previous
		if running {
			a.startKernel()
		}
		return errors.New(tr("保存失败: ") + err.Error())
	}
	a.successNotice(tr("本地配置已保存"))
	if running {
		a.notice += tr("并应用")
	}
	return nil
}

func writeLocalConfig(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".local-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
