package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dkst/room/internal/store"
)

const (
	appName         = "DKST Agent Room"
	appID           = "com.dinkisstyle.agentroom"
	copyrightNotice = "2026 (C) DINKI'ssTyle"
)

func inMacBundle() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	path, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(path), "..", "Info.plist"))
	return err == nil
}

func applicationIcon(assets fs.FS) []byte {
	// Preserve Icon Composer's appearance variants in the signed macOS bundle.
	if inMacBundle() {
		return nil
	}
	icon, err := fs.ReadFile(assets, "web/icon-512.png")
	store.Must(err)
	return icon
}

func setupMacMenu(app *application.App, show func()) {
	menu := app.NewMenu()
	menu.AddRole(application.AppMenu)
	about := menu.FindByRole(application.About)
	about.SetLabel(appName + "에 관하여")
	if !inMacBundle() {
		// The development executable has no Info.plist for the standard panel.
		about.SetRole(application.NoRole)
	}
	file := menu.AddSubmenu("파일")
	file.Add("관리창 열기").SetAccelerator("CmdOrCtrl+1").OnClick(func(*application.Context) { show() })
	file.AddRole(application.CloseWindow)
	edit := menu.AddSubmenu("편집")
	edit.AddRole(application.Undo).AddRole(application.Redo)
	edit.AddSeparator()
	edit.AddRole(application.Cut).AddRole(application.Copy).AddRole(application.Paste).AddRole(application.Delete).AddRole(application.SelectAll)
	view := menu.AddSubmenu("보기")
	view.AddRole(application.ResetZoom).AddRole(application.ZoomIn).AddRole(application.ZoomOut)
	view.AddSeparator()
	view.AddRole(application.ToggleFullscreen)
	window := menu.AddSubmenu("윈도우")
	window.AddRole(application.Minimise).AddRole(application.Zoom).AddRole(application.BringAllToFront)
	for role, label := range map[application.Role]string{
		application.Hide:             appName + " 가리기",
		application.HideOthers:       "기타 가리기",
		application.UnHide:           "모두 보기",
		application.Quit:             appName + " 종료",
		application.ServicesMenu:     "서비스",
		application.CloseWindow:      "창 닫기",
		application.Undo:             "실행 취소",
		application.Redo:             "다시 실행",
		application.Cut:              "오려두기",
		application.Copy:             "복사",
		application.Paste:            "붙여넣기",
		application.Delete:           "삭제",
		application.SelectAll:        "모두 선택",
		application.ResetZoom:        "실제 크기",
		application.ZoomIn:           "확대",
		application.ZoomOut:          "축소",
		application.ToggleFullscreen: "전체 화면 전환",
		application.Minimise:         "최소화",
		application.Zoom:             "확대/축소",
		application.BringAllToFront:  "모두 앞으로 가져오기",
	} {
		if item := menu.FindByRole(role); item != nil {
			item.SetLabel(label)
		}
	}
	app.Menu.SetApplicationMenu(menu)
}
