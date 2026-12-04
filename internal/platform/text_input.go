package platform

import (
	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"
)

// TextInputCaret overrides the native IME position for an HTML control.
type TextInputCaret struct {
	ControlID string
	Bounds    func() (input.TextInputRect, bool)
}

// SyncTextInputCaretSystem runs after Onix resolves the HTML control's own caret.
func SyncTextInputCaretSystem() ecs.SystemConfig {
	return ecs.SystemConfig{
		Name:   "sync_native_text_input_caret",
		After:  []string{"sync_ui_text_input"},
		System: syncTextInputCaret,
	}
}

func syncTextInputCaret(ctx *ecs.SystemContext) error {
	focus, _ := ctx.World.GetResource[*scene.InputFocus]()
	if focus == nil || focus.Keyboard == 0 {
		return nil
	}
	field, ok := ctx.World.Get[htmlui.Focusable](focus.Keyboard)
	if !ok {
		return nil
	}
	// The HTML surface survives a layout rebuild that replaces the focused field.
	source, ok := ctx.World.Get[TextInputCaret](field.Owner)
	if !ok || source.ControlID != field.ID {
		return nil
	}
	state, _ := ctx.World.GetResource[*input.State]()
	if state.TextInputConfig().Active {
		if caret, ok := source.Bounds(); ok {
			state.SetTextInputCaret(caret)
		}
	}
	return nil
}
