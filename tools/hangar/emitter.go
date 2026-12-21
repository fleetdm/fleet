package main

import (
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// wailsEmitter adapts the process engine's Emitter interface to Wails'
// event bus. The app pointer is set right after application.New, which
// sidesteps the app↔services construction cycle; it's atomic because the
// agent socket is already serving by then.
type wailsEmitter struct {
	app atomic.Pointer[application.App]
}

func (e *wailsEmitter) Emit(name string, data any) {
	if app := e.app.Load(); app != nil {
		app.Event.Emit(name, data)
	}
}
