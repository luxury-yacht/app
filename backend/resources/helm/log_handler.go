package helm

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// logHandler writes Helm's own log to the application log. Helm returns every
// failure it logs as an error, so its highest level here is a warning: the
// caller reports the failure, and an error entry would report it twice.
type logHandler struct {
	logger applog.Logger
	attrs  string
}

func (h logHandler) Enabled(context.Context, slog.Level) bool { return h.logger != nil }

func (h logHandler) Handle(_ context.Context, record slog.Record) error {
	var attrs []slog.Attr
	record.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, attr)
		return true
	})
	message := record.Message + h.attrs + formatAttrs(attrs)
	switch {
	case record.Level >= slog.LevelWarn:
		applog.Warn(h.logger, message, logsources.Helm)
	case record.Level >= slog.LevelInfo:
		applog.Info(h.logger, message, logsources.Helm)
	default:
		applog.Debug(h.logger, message, logsources.Helm)
	}
	return nil
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs += formatAttrs(attrs)
	return h
}

// WithGroup keeps attribute names as they are; Helm logs no groups.
func (h logHandler) WithGroup(string) slog.Handler { return h }

func formatAttrs(attrs []slog.Attr) string {
	var text strings.Builder
	for _, attr := range attrs {
		fmt.Fprintf(&text, " %s=%v", attr.Key, attr.Value)
	}
	return text.String()
}
