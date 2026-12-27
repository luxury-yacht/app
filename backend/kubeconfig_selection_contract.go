package backend

import (
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// kubeconfigSelection captures a parsed kubeconfig path/context selection.
type kubeconfigSelection struct {
	Path    string
	Context string
	Raw     string
}

// colonPathDelimiter ends a path that has a colon of its own. A context name can contain
// colons and slashes too, so only a character that no path can contain tells them apart.
const colonPathDelimiter = "\x00"

// splitSelectionParts distinguishes a bare path from an explicitly empty context,
// preserving Windows drive letters and spaces in both names.
func splitSelectionParts(selection string) (path, context string, hasDelimiter bool) {
	if path, context, found := strings.Cut(selection, colonPathDelimiter); found {
		return path, context, true
	}
	delimiter := selectionDelimiterIndex(selection)
	if delimiter == -1 {
		return selection, "", false
	}
	return selection[:delimiter], selection[delimiter+1:], true
}

// selectionDelimiterIndex finds the path/context delimiter while skipping Windows drive prefixes.
func selectionDelimiterIndex(value string) int {
	if value == "" {
		return -1
	}
	start := 0
	if len(value) >= 2 && isAlpha(value[0]) && value[1] == ':' {
		if len(value) == 2 || (len(value) > 2 && value[2] != ':') {
			start = 2
		}
	}
	idx := strings.Index(value[start:], ":")
	if idx == -1 {
		return -1
	}
	return start + idx
}

func isAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// String renders the selection as text that parseKubeconfigSelection reads back, for saved
// data and the frontend. People read label.
func (s kubeconfigSelection) String() string {
	if selectionDelimiterIndex(s.Path) >= 0 {
		return s.Path + colonPathDelimiter + s.Context
	}
	return s.label()
}

func (s kubeconfigSelection) label() string {
	if s.Context == "" {
		return s.Path
	}
	return s.Path + ":" + s.Context
}

// parseKubeconfigSelection splits the text of a selection into its components.
func parseKubeconfigSelection(selection string) (kubeconfigSelection, error) {
	if strings.TrimSpace(selection) == "" {
		return kubeconfigSelection{}, errorstatus.BadRequest(fmt.Errorf("kubeconfig selection is empty"))
	}

	path, ctx, hasDelimiter := splitSelectionParts(selection)
	parsed := kubeconfigSelection{Path: path, Context: ctx, Raw: selection}
	if strings.TrimSpace(parsed.Path) == "" {
		return kubeconfigSelection{}, errorstatus.BadRequest(fmt.Errorf("kubeconfig selection missing path"))
	}
	if hasDelimiter && ctx == "" {
		return kubeconfigSelection{}, errorstatus.BadRequest(fmt.Errorf("kubeconfig selection missing context"))
	}
	return parsed, nil
}
