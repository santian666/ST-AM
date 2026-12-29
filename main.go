package main

import (
	_ "embed"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	"fymuse/assets"
	"fymuse/internal/store"
	"fymuse/internal/sys"
	"fymuse/internal/uiapp"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

//go:embed version.json
var versionJSON []byte

func resolveDataDir() string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		dataPath := filepath.Join(dir, "data")
		if err := os.MkdirAll(dataPath, 0o755); err == nil {
			probe := filepath.Join(dataPath, ".writable")
			if err := os.WriteFile(probe, []byte("1"), 0o644); err == nil {
				_ = os.Remove(probe)
				return dataPath
			}
		}
	}
	appData := os.Getenv("APPDATA")
	if appData == "" {
		appData, _ = os.UserConfigDir()
	}
	return filepath.Join(appData, "STMultiAccount")
}

func main() {
	meta := assets.ParseVersion(versionJSON)
	mygo.App.SetName(meta.Name)
	mygo.App.SetVersion(meta.Version)

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	st, err := store.Open(resolveDataDir())
	if err != nil {
		log.Fatalf("初始化本地存储失败: %v", err)
	}
	defer st.Close()

	appUI := uiapp.NewAppUI(st, meta.Version)
	var mainWin *mygo.Window
	var quitting atomic.Bool
	appUI.BindQuitHandler(func() {
		quitting.Store(true)
		mygo.App.Quit()
	})

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		if mainWin != nil {
			mainWin.Show()
			mainWin.Focus()
		}
	})

	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		quitting.Store(true)
		appUI.Shutdown()
	})

	mygo.App.WhenReady(func() {
		initW, initH := sys.FitWindowToWorkArea(1320, 830)
		mainWin = mygo.NewWindow(mygo.WindowOptions{
			Title:           meta.Name,
			Width:           initW,
			Height:          initH,
			MinWidth:        920,
			MinHeight:       560,
			TitleBarStyle:   mygo.TitleBarHidden,
			TitleBarHeight:  40,
			BackgroundColor: "light-dark(#f2f5fa, #0f172a)",
			StateKey:        "st-multi-account-main-v2",
			Content:         ui.View(appUI.View),
		})
		_ = mainWin.SetIcon(assets.IconPNG)
		appUI.BindWindow(mainWin)

		mainWin.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() && appUI.ShouldMinimizeToTray() {
				e.PreventDefault()
				mainWin.Hide()
			}
		})

		trayMenu := mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "显示 " + meta.Name,
				Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
					if mainWin != nil {
						mainWin.Show()
						mainWin.Focus()
					}
				},
			},
			mygo.Separator(),
			{
				Label: "彻底退出程序",
				Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
					quitting.Store(true)
					mygo.App.Quit()
				},
			},
		})
		if tray, err := mygo.NewTray(mygo.TrayOptions{
			ID:      "st-multi-account-tray",
			Icon:    assets.TrayPNG,
			ToolTip: meta.Name + " v" + meta.Version,
			Menu:    trayMenu,
		}); err == nil {
			tray.OnClick(func() {
				if mainWin != nil {
					mainWin.Show()
					mainWin.Focus()
				}
			})
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
