//go:build !headless

package backend

import (
	"errors"

	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type desktopResourceStream struct{ streammux.Conn }

func (conn desktopResourceStream) SendJSON(value any) error {
	err := conn.Conn.SendJSON(value)
	if errors.Is(err, application.ErrStreamTooLarge) {
		return streammux.ErrFrameTooLarge
	}
	return err
}

// HandleResourceStream serves the refresh-resource named stream registered by
// application composition.
func (c *RefreshCoordinator) HandleResourceStream(conn *application.StreamConn) {
	if err := c.serveQueryStream(conn.Context(), desktopResourceStream{conn}); err != nil {
		_ = conn.SendJSON(streammux.ErrorMessage("", err))
	}
}

// HandleContainerLogsStream serves the container-logs named stream registered
// by application composition.
func (c *RefreshCoordinator) HandleContainerLogsStream(conn *application.StreamConn) {
	c.serveContainerLogsStream(conn)
}
