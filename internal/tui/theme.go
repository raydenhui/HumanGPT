package tui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/store"
)

type theme struct {
	headerBar        lipgloss.Style
	headerTitle      lipgloss.Style
	headerMeta       lipgloss.Style
	tabActive        lipgloss.Style
	tabInactive      lipgloss.Style
	pillConnected    lipgloss.Style
	pillDisconnected lipgloss.Style
	paneFocused      lipgloss.Style
	paneUnfocused    lipgloss.Style
	sectionTitle     lipgloss.Style
	itemSelected     lipgloss.Style
	itemNormal       lipgloss.Style
	itemMeta         lipgloss.Style
	muted            lipgloss.Style
	lockedBox        lipgloss.Style
	modalBox         lipgloss.Style
	footerBar        lipgloss.Style
	keyHint          lipgloss.Style
	keyLabel         lipgloss.Style
	toastInfo        lipgloss.Style
	toastSuccess     lipgloss.Style
	toastError       lipgloss.Style
	badgeBase        lipgloss.Style
}

func newTheme() theme {
	accent := lipgloss.AdaptiveColor{Light: "#0f766e", Dark: "#2dd4bf"}
	fg := lipgloss.AdaptiveColor{Light: "#1f2937", Dark: "#e5e7eb"}
	dim := lipgloss.AdaptiveColor{Light: "#6b7280", Dark: "#9ca3af"}
	border := lipgloss.AdaptiveColor{Light: "#d1d5db", Dark: "#374151"}
	surface := lipgloss.AdaptiveColor{Light: "#f3f4f6", Dark: "#1f2937"}
	selectedBg := lipgloss.AdaptiveColor{Light: "#ccfbf1", Dark: "#134e4a"}
	green := lipgloss.AdaptiveColor{Light: "#15803d", Dark: "#4ade80"}
	red := lipgloss.AdaptiveColor{Light: "#b91c1c", Dark: "#f87171"}
	amber := lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#fbbf24"}

	return theme{
		headerBar: lipgloss.NewStyle().
			Padding(0, 1).
			BorderStyle(lipgloss.NormalBorder()).
			BorderBottom(true).
			BorderForeground(border),
		headerTitle: lipgloss.NewStyle().Bold(true).Foreground(accent),
		headerMeta:  lipgloss.NewStyle().Foreground(dim),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#ffffff", Dark: "#0f172a"}).
			Background(accent).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(fg).
			Background(surface).
			Padding(0, 1),
		pillConnected: lipgloss.NewStyle().
			Bold(true).
			Foreground(green),
		pillDisconnected: lipgloss.NewStyle().
			Bold(true).
			Foreground(red),
		paneFocused: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Padding(0, 1),
		paneUnfocused: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(border).
			Padding(0, 1),
		sectionTitle: lipgloss.NewStyle().Bold(true).Foreground(accent),
		itemSelected: lipgloss.NewStyle().
			Bold(true).
			Foreground(fg).
			Background(selectedBg),
		itemNormal: lipgloss.NewStyle().Foreground(fg),
		itemMeta:   lipgloss.NewStyle().Foreground(dim),
		muted:      lipgloss.NewStyle().Foreground(dim),
		lockedBox: lipgloss.NewStyle().
			Foreground(amber).
			Background(surface).
			Padding(0, 1),
		modalBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Padding(1, 2),
		footerBar: lipgloss.NewStyle().
			Padding(0, 1).
			BorderStyle(lipgloss.NormalBorder()).
			BorderTop(true).
			BorderForeground(border),
		keyHint:  lipgloss.NewStyle().Bold(true).Foreground(accent),
		keyLabel: lipgloss.NewStyle().Foreground(dim),
		toastInfo: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		toastSuccess: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		toastError: lipgloss.NewStyle().
			Foreground(red).
			Bold(true),
		badgeBase: lipgloss.NewStyle().Bold(true).Padding(0, 1),
	}
}

func (t theme) roleBadge(role string) lipgloss.Style {
	switch role {
	case "system", "developer":
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#6d28d9", Dark: "#c4b5fd"})
	case "user":
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#047857", Dark: "#34d399"})
	case "assistant":
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#fbbf24"})
	case "tool":
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#be123c", Dark: "#fb7185"})
	default:
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#374151", Dark: "#d1d5db"})
	}
}

func (t theme) stateBadge(state string) lipgloss.Style {
	switch state {
	case store.StatePending:
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#fbbf24"})
	case store.StateAnswered, store.StateStreamed:
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#15803d", Dark: "#4ade80"})
	case store.StateTimedOut, store.StateDiscarded, store.StateInterrupted, store.StateCancelled:
		return t.badgeBase.Foreground(lipgloss.AdaptiveColor{Light: "#b91c1c", Dark: "#f87171"})
	default:
		return t.badgeBase
	}
}

func (t theme) toastStyle(isErr bool) lipgloss.Style {
	if isErr {
		return t.toastError
	}
	return t.toastSuccess
}

func (t theme) paneStyle(focused bool) lipgloss.Style {
	if focused {
		return t.paneFocused
	}
	return t.paneUnfocused
}
