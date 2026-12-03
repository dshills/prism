package reports

import (
	"cmp"
	"slices"
)

// visibleWidgets are the widgets of a dashboard that v may see, in layout
// order.
func visibleWidgets(ws []Widget, v Viewer) []Widget {
	out := make([]Widget, 0, len(ws))
	for _, w := range ws {
		if canSee(v, w) {
			out = append(out, w)
		}
	}
	slices.SortStableFunc(out, func(a, b Widget) int {
		return cmp.Compare(a.Position, b.Position)
	})
	return out
}

// canSee reports whether v may see w: hidden widgets are seen by no one,
// and a widget above v's role only by the users it was shared with.
func canSee(v Viewer, w Widget) bool {
	if w.Hidden {
		return false
	}
	if v.Role >= w.MinRole {
		return true
	}
	return slices.Contains(w.SharedWith, v.UserID)
}
