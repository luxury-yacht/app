package appwindow

import "github.com/luxury-yacht/app/internal/panelwindow"

func (r *Registry) windowRevision(name string) *panelwindow.WorkspaceRevision {
	if r.workspace == nil {
		return nil
	}
	state := r.workspace.WorkspaceWindow(name)
	return &state
}
