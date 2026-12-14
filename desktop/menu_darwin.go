package main

/*
#cgo CFLAGS: -mmacosx-version-min=13.0
#cgo LDFLAGS: -framework ServiceManagement -framework AppKit -framework UniformTypeIdentifiers
void createStatusMenu(void);
int loginStatus(void);
int setLogin(int);
*/
import "C"
import (
	"context"
	"errors"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

var menuAction func(int)

func installMenu(b *Bridge, ctx context.Context) {
	menuAction = func(action int) {
		switch action {
		case 1:
			b.show("")
		case 2:
			b.show("join")
		case 3:
			runtime.Quit(ctx)
		}
	}
	C.createStatusMenu()
}

//export peerwayAction
func peerwayAction(action C.int) { go menuAction(int(action)) }

func (b *Bridge) Login() bool { return C.loginStatus() == 1 }
func (b *Bridge) SetLogin(enabled bool) error {
	var value C.int
	if enabled {
		value = 1
	}
	if C.setLogin(value) == 0 {
		return errors.New("Check Peerway under System Settings → General → Login Items.")
	}
	return nil
}
