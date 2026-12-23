package server

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMacEditMenu(t *testing.T) {
	app := application.New(application.Options{Name: appName, Description: copyrightNotice})
	setupMacMenu(app, func() {})
	menu := app.Menu.GetApplicationMenu()
	if menu.FindByLabel(appName+"에 관하여") == nil {
		t.Fatal("missing About item")
	}
	for role, label := range map[application.Role]string{
		application.Undo: "실행 취소", application.Redo: "다시 실행", application.Cut: "오려두기",
		application.Copy: "복사", application.Paste: "붙여넣기", application.SelectAll: "모두 선택",
	} {
		item := menu.FindByRole(role)
		if item == nil || item.Label() != label || item.GetAccelerator() == "" {
			t.Errorf("missing menu command or shortcut: %s", label)
		}
	}
}
