package tui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/store"
)

type theme struct {
	name             string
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
	sentInline       lipgloss.Style
	modalBox         lipgloss.Style
	footerBar        lipgloss.Style
	keyHint          lipgloss.Style
	keyLabel         lipgloss.Style
	toastInfo        lipgloss.Style
	toastSuccess     lipgloss.Style
	toastError       lipgloss.Style
	badgeBase        lipgloss.Style
}

func newTheme() theme { return newThemeByName("dark") }

func nextThemeName(cur string) string {
	switch cur {
	case "dark":
		return "light"
	case "light":
		return "high-contrast"
	default:
		return "dark"
	}
}

func newThemeByName(name string) theme {
	switch name {
	case "light":
		return buildTheme(
			"light",
			lipgloss.Color("#0f766e"),
			lipgloss.Color("#111827"),
			lipgloss.Color("#4b5563"),
			lipgloss.Color("#cbd5e1"),
			lipgloss.Color("#f1f5f9"),
			lipgloss.Color("#ccfbf1"),
			lipgloss.Color("#15803d"),
			lipgloss.Color("#b91c1c"),
			lipgloss.Color("#b45309"),
			lipgloss.Color("#ffffff"),
			lipgloss.Color("#92400e"),
			lipgloss.Color("#fef3c7"),
		)
	case "high-contrast":
		return buildTheme(
			"high-contrast",
			lipgloss.Color("#22d3ee"),
			lipgloss.Color("#ffffff"),
			lipgloss.Color("#d1d5db"),
			lipgloss.Color("#e5e7eb"),
			lipgloss.Color("#111827"),
			lipgloss.Color("#0e7490"),
			lipgloss.Color("#4ade80"),
			lipgloss.Color("#ff6b6b"),
			lipgloss.Color("#fde047"),
			lipgloss.Color("#000000"),
			lipgloss.Color("#000000"),
			lipgloss.Color("#fde047"),
		)
	default:
		return buildTheme(
			"dark",
			lipgloss.AdaptiveColor{Light: "#0f766e", Dark: "#2dd4bf"},
			lipgloss.AdaptiveColor{Light: "#1f2937", Dark: "#e5e7eb"},
			lipgloss.AdaptiveColor{Light: "#6b7280", Dark: "#9ca3af"},
			lipgloss.AdaptiveColor{Light: "#d1d5db", Dark: "#374151"},
			lipgloss.AdaptiveColor{Light: "#f3f4f6", Dark: "#1f2937"},
			lipgloss.AdaptiveColor{Light: "#ccfbf1", Dark: "#134e4a"},
			lipgloss.AdaptiveColor{Light: "#15803d", Dark: "#4ade80"},
			lipgloss.AdaptiveColor{Light: "#b91c1c", Dark: "#f87171"},
			lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#fbbf24"},
			lipgloss.AdaptiveColor{Light: "#ffffff", Dark: "#0f172a"},
			lipgloss.AdaptiveColor{Light: "#92400e", Dark: "#fbbf24"},
			lipgloss.AdaptiveColor{Light: "#fef3c7", Dark: "#3b2f13"},
		)
	}
}

func buildTheme(name string, accent, fg, dim, border, surface, selectedBg, green, red, amber, tabText, sentFg, sentBg lipgloss.TerminalColor) theme {
	return theme{
		name: name,
		headerBar: lipgloss.NewStyle().
			Padding(0, 1).
			BorderStyle(lipgloss.NormalBorder()).
			BorderBottom(true).
			BorderForeground(border),
		headerTitle: lipgloss.NewStyle().Bold(true).Foreground(accent),
		headerMeta:  lipgloss.NewStyle().Foreground(dim),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(tabText).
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
		sentInline: lipgloss.NewStyle().
			Foreground(sentFg).
			Background(sentBg),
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
	case store.StateTimedOut, store.StateDiscarded, store.StateInterrupted, store.StateCancelled, store.StateErrored:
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
