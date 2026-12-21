package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/schema"
)

const (
	tabQueue = iota
	tabHistory
	tabTemplates
	tabSettings
)

// Options configures the operator TUI.
type Options struct {
	Client      *client.Client
	ServerLabel string
	DisableSSE  bool // skips the background SSE stream (used by deterministic tests)
}

// Run launches the interactive Bubble Tea program and blocks until it exits.
func Run(ctx context.Context, opts Options) error {
	m := New(opts)
	m.ctx = ctx
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx))
	_, err := p.Run()
	return err
}

type deltaWork struct {
	requestID string
	text      string
}

type submitWork struct {
	requestID  string
	text       string
	toolCalls  []openai.ToolCall
	streamMode string
}

// Model is the Bubble Tea state for the operator UI.
type Model struct {
	ctx         context.Context
	client      *client.Client
	serverLabel string
	disableSSE  bool
	theme       theme

	width  int
	height int

	activeTab int
	connected bool
	meta      *client.Meta

	pending       []client.RequestItem
	pendingIdx    int
	pendingFilter string

	history       []client.RequestItem
	historyIdx    int
	historyFilter string

	filtering   bool
	filterInput textinput.Model

	detail      *client.RequestDetail
	detailID    string
	detailFocus bool
	showRaw     bool
	viewport    viewport.Model

	composer      textarea.Model
	composing     bool
	drafts        map[string]string
	locked        map[string]string
	modeOverrides map[string]string
	charBufs      map[string]*CharBuffer
	charSeq       map[string]int
	nowFunc       func() time.Time
	stagedCalls   map[string][]openai.ToolCall
	toolModal     toolModal
	errorModal    errorModal

	deltaQueue    []deltaWork
	deltaInFlight bool
	pendingSubmit *submitWork
	submitting    bool

	templates    []client.Template
	tplIdx       int
	tplPicking   bool
	tplPickIdx   int
	tplEditing   bool
	tplNameInput textinput.Model
	tplBodyInput textarea.Model
	tplFocusBody bool

	settings        client.Settings
	models          []client.ModelEntry
	settingsIdx     int
	modelEditing    bool
	modelAdding     bool
	modelIDInput    textinput.Model
	modelDescInput  textinput.Model
	modelFocusDesc  bool
	apiKeyEditing   bool
	apiKeyInput     textinput.Model
	showAPIKey      bool
	timeoutEditing  bool
	timeoutInput    textinput.Model
	snippetOpen     bool
	exportOpen      bool
	imageViewerOpen bool
	imageViewerIdx  int

	showHelp   bool
	toast      string
	toastIsErr bool
	toastSeq   int

	zones               *zoneManager
	selection           textSelection
	detailBaseContent   string
	toolDescBaseContent string
	lastClickZone       string
	lastClickAt         time.Time

	sseEvents <-chan client.Event
	sseErrc   <-chan error
	sseCancel context.CancelFunc
}

// New builds a Model ready for tea.NewProgram or direct test driving.
func New(opts Options) *Model {
	comp := textarea.New()
	comp.Placeholder = "Type your answer... (Ctrl+S or Alt+Enter to send)"
	comp.ShowLineNumbers = false
	comp.Prompt = ""
	comp.CharLimit = 0
	comp.SetHeight(4)
	comp.SetWidth(60)

	filterIn := textinput.New()
	filterIn.Placeholder = "Filter by id, model, or snippet..."
	filterIn.Prompt = "/ "

	tplName := textinput.New()
	tplName.Placeholder = "Template name"
	tplName.Prompt = "Name: "

	tplBody := textarea.New()
	tplBody.Placeholder = "Template reply text..."
	tplBody.ShowLineNumbers = false
	tplBody.Prompt = ""
	tplBody.CharLimit = 0
	tplBody.SetHeight(6)
	tplBody.SetWidth(52)

	modelID := textinput.New()
	modelID.Placeholder = "Model ID (e.g. team/gpt-4o)"
	modelID.Prompt = "ID:   "

	modelDesc := textinput.New()
	modelDesc.Placeholder = "Description"
	modelDesc.Prompt = "Desc: "

	apiKeyIn := textinput.New()
	apiKeyIn.Placeholder = "Empty = accept any key (Ctrl+G to generate)"
	apiKeyIn.Prompt = "Key:  "
	apiKeyIn.Width = 44

	timeoutIn := textinput.New()
	timeoutIn.Placeholder = "Seconds (0 = never expire)"
	timeoutIn.Prompt = "Timeout (s): "
	timeoutIn.Width = 24

	vp := viewport.New(60, 12)

	label := opts.ServerLabel
	if label == "" && opts.Client != nil {
		label = opts.Client.BaseURL()
	}

	return &Model{
		ctx:            context.Background(),
		client:         opts.Client,
		serverLabel:    label,
		disableSSE:     opts.DisableSSE,
		theme:          newTheme(),
		width:          100,
		height:         30,
		settings:       client.Settings{StreamMode: openai.ModeWordChunk, CharGraceMS: 250},
		filterInput:    filterIn,
		viewport:       vp,
		composer:       comp,
		drafts:         map[string]string{},
		locked:         map[string]string{},
		modeOverrides:  map[string]string{},
		charBufs:       map[string]*CharBuffer{},
		charSeq:        map[string]int{},
		nowFunc:        time.Now,
		stagedCalls:    map[string][]openai.ToolCall{},
		tplNameInput:   tplName,
		tplBodyInput:   tplBody,
		modelIDInput:   modelID,
		modelDescInput: modelDesc,
		apiKeyInput:    apiKeyIn,
		timeoutInput:   timeoutIn,
		zones:          newZoneManager(),
	}
}

// ---------------------------------------------------------------- messages

type metaLoadedMsg struct {
	meta *client.Meta
	err  error
}

type requestsLoadedMsg struct {
	done  bool
	items []client.RequestItem
	err   error
}

type detailLoadedMsg struct {
	id     string
	detail *client.RequestDetail
	err    error
}

type templatesLoadedMsg struct {
	items []client.Template
	err   error
}

type settingsLoadedMsg struct {
	settings *client.Settings
	models   []client.ModelEntry
	err      error
}

type deltaDoneMsg struct {
	requestID string
	err       error
}

type actionDoneMsg struct {
	toast           string
	err             error
	refresh         bool
	reloadTemplates bool
	clearID         string
}

type templateSavedMsg struct {
	name string
	err  error
}

type settingsSavedMsg struct {
	settings *client.Settings
	toast    string
	err      error
}

type modelSavedMsg struct {
	err error
}

type sseStartedMsg struct {
	events <-chan client.Event
	errc   <-chan error
	cancel context.CancelFunc
}

type sseEventMsg struct {
	ev client.Event
}

type sseClosedMsg struct {
	err error
}

type sseReconnectMsg struct{}

type charFlushMsg struct {
	requestID string
	seq       int
}

type rulesReloadedMsg struct {
	rules int
	auto  int
	err   error
}

type clearToastMsg struct {
	seq int
}

// ---------------------------------------------------------------- Init

// Init loads initial server data and starts the live event stream.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.loadMeta(),
		m.loadRequests(false),
		m.loadTemplates(),
		m.loadSettings(),
	}
	if !m.disableSSE {
		cmds = append(cmds, m.startSSE())
	}
	return tea.Batch(cmds...)
}

func opContext(base context.Context) (context.Context, context.CancelFunc) {
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, 10*time.Second)
}

func (m *Model) loadMeta() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		meta, err := c.Meta(ctx)
		return metaLoadedMsg{meta: meta, err: err}
	}
}

func (m *Model) loadRequests(done bool) tea.Cmd {
	c, base := m.client, m.ctx
	search := m.pendingFilter
	if done {
		search = m.historyFilter
	}
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		items, err := c.ListRequests(ctx, done, search, 200)
		return requestsLoadedMsg{done: done, items: items, err: err}
	}
}

func (m *Model) loadDetail(id string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		d, err := c.GetRequest(ctx, id)
		return detailLoadedMsg{id: id, detail: d, err: err}
	}
}

func (m *Model) loadTemplates() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		items, err := c.ListTemplates(ctx)
		return templatesLoadedMsg{items: items, err: err}
	}
}

func (m *Model) loadSettings() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		s, err := c.GetSettings(ctx)
		if err != nil {
			return settingsLoadedMsg{err: err}
		}
		models, err := c.ListModels(ctx)
		return settingsLoadedMsg{settings: s, models: models, err: err}
	}
}

func (m *Model) startSSE() tea.Cmd {
	c := m.client
	base := m.ctx
	if base == nil {
		base = context.Background()
	}
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(base)
		events, errc := c.Subscribe(ctx)
		return sseStartedMsg{events: events, errc: errc, cancel: cancel}
	}
}

func (m *Model) waitSSE() tea.Cmd {
	events, errc := m.sseEvents, m.sseErrc
	if events == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-events
		if ok {
			return sseEventMsg{ev: ev}
		}
		var err error
		if errc != nil {
			err = <-errc
		}
		return sseClosedMsg{err: err}
	}
}

func (m *Model) setToast(msg string, isErr bool) tea.Cmd {
	m.toast = msg
	m.toastIsErr = isErr
	m.toastSeq++
	seq := m.toastSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return clearToastMsg{seq: seq}
	})
}

// ---------------------------------------------------------------- Update

// Update handles Bubble Tea messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		return m, nil

	case clearToastMsg:
		if msg.seq == m.toastSeq {
			m.toast = ""
		}
		return m, nil

	case metaLoadedMsg:
		if msg.err != nil {
			m.connected = false
			return m, m.setToast(msg.err.Error(), true)
		}
		m.meta = msg.meta
		m.connected = true
		m.settings = msg.meta.Settings
		m.applyThemeFromSettings()
		m.models = msg.meta.Models
		return m, nil

	case requestsLoadedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		if msg.done {
			m.history = msg.items
			m.historyIdx = clampIdx(m.historyIdx, len(m.history))
			if m.activeTab == tabHistory {
				return m, m.ensureSelectedDetail()
			}
			return m, nil
		}
		m.pending = msg.items
		m.pendingIdx = clampIdx(m.pendingIdx, len(m.pending))
		if m.activeTab == tabQueue {
			return m, m.ensureSelectedDetail()
		}
		return m, nil

	case detailLoadedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		// Ignore stale responses after selection moved on.
		if sel := m.selectedItem(); sel == nil || sel.ID != msg.id {
			return m, nil
		}
		changed := m.detailID != msg.id
		if changed {
			m.clearSelection()
		}
		m.detail = msg.detail
		m.detailID = msg.id
		if m.locked[msg.id] == "" && msg.detail.Emitted != "" {
			m.locked[msg.id] = msg.detail.Emitted
		}
		m.syncComposerToSelected()
		m.refreshViewport()
		if changed {
			m.viewport.GotoTop()
		}
		return m, nil

	case templatesLoadedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		m.templates = msg.items
		m.tplIdx = clampIdx(m.tplIdx, len(m.templates))
		m.tplPickIdx = clampIdx(m.tplPickIdx, len(m.templates))
		return m, nil

	case settingsLoadedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		if msg.settings != nil {
			m.settings = *msg.settings
			m.applyThemeFromSettings()
		}
		if msg.models != nil {
			m.models = msg.models
			m.settingsIdx = clampIdx(m.settingsIdx, len(m.models))
		}
		return m, nil

	case charFlushMsg:
		if m.charSeq[msg.requestID] != msg.seq {
			return m, nil
		}
		return m, m.flushCharBuffer(msg.requestID)

	case rulesReloadedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		return m, tea.Batch(
			m.loadMeta(),
			m.setToast(fmt.Sprintf("Reloaded %d rules (%d auto)", msg.rules, msg.auto), false),
		)

	case deltaDoneMsg:
		m.deltaInFlight = false
		if msg.err != nil {
			// Drop queued deltas and pending submit for a failed request so we
			// don't keep firing against a request that already left pending.
			m.dropQueuedFor(msg.requestID)
			return m, m.setToast(msg.err.Error(), true)
		}
		if len(m.deltaQueue) > 0 {
			return m, m.flushDeltaQueue()
		}
		if m.pendingSubmit != nil {
			sub := m.pendingSubmit
			m.pendingSubmit = nil
			return m, m.sendAnswer(sub.requestID, sub.text, sub.toolCalls, sub.streamMode)
		}
		return m, nil

	case editorFinishedMsg:
		raw, readErr := os.ReadFile(msg.path)
		_ = os.Remove(msg.path)
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		if readErr != nil {
			return m, m.setToast(readErr.Error(), true)
		}
		trimmed := strings.TrimSpace(string(raw))
		if msg.fromForm && m.applyJSONToToolForm(trimmed) {
			m.toolModal.rawMode = false
			m.toolModal.validationErrs = nil
			if len(m.toolModal.fieldInputs) > 0 {
				m.toolModal.fieldIdx = clampIdx(m.toolModal.fieldIdx, len(m.toolModal.fieldInputs))
				m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
				m.toolModal.fieldInputs[m.toolModal.fieldIdx].CursorEnd()
			}
			m.syncToolDescViewport(false)
			return m, m.setToast("Loaded arguments from editor", false)
		}
		m.toolModal.rawMode = true
		m.toolModal.validationErrs = nil
		m.toolModal.rawInput.SetValue(trimmed)
		m.toolModal.rawInput.Focus()
		m.toolModal.rawInput.CursorEnd()
		m.syncToolDescViewport(false)
		return m, m.setToast("Loaded JSON from editor", false)

	case actionDoneMsg:
		m.submitting = false
		var cmds []tea.Cmd
		if msg.err != nil {
			cmds = append(cmds, m.setToast(msg.err.Error(), true))
		} else {
			if msg.clearID != "" {
				delete(m.drafts, msg.clearID)
				delete(m.locked, msg.clearID)
				delete(m.modeOverrides, msg.clearID)
				delete(m.charBufs, msg.clearID)
				delete(m.stagedCalls, msg.clearID)
				if sel := m.selectedItem(); sel != nil && sel.ID == msg.clearID {
					m.composer.SetValue("")
				}
			}
			if msg.toast != "" {
				cmds = append(cmds, m.setToast(msg.toast, false))
			}
		}
		if msg.refresh {
			cmds = append(cmds, m.loadMeta(), m.loadRequests(false), m.loadRequests(true))
		}
		if msg.reloadTemplates {
			cmds = append(cmds, m.loadTemplates())
		}
		return m, tea.Batch(cmds...)

	case templateSavedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		m.tplEditing = false
		return m, tea.Batch(m.loadTemplates(), m.setToast("Saved template "+msg.name, false))

	case settingsSavedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		if msg.settings != nil {
			m.settings = *msg.settings
			m.applyThemeFromSettings()
		}
		toast := msg.toast
		if toast == "" {
			toast = "Settings updated"
		}
		return m, tea.Batch(m.loadMeta(), m.setToast(toast, false))

	case modelSavedMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		m.modelEditing = false
		return m, tea.Batch(m.loadSettings(), m.loadMeta(), m.setToast("Model saved", false))

	case sseStartedMsg:
		if m.sseCancel != nil {
			m.sseCancel()
		}
		m.sseEvents, m.sseErrc, m.sseCancel = msg.events, msg.errc, msg.cancel
		m.connected = true
		return m, m.waitSSE()

	case sseEventMsg:
		cmds := []tea.Cmd{m.waitSSE()}
		switch msg.ev.Type {
		case "hello":
			m.connected = true
		case "request.created", "request.updated":
			if msg.ev.Type == "request.created" && m.settings.Bell {
				ringBell()
			}
			cmds = append(cmds, m.loadMeta(), m.loadRequests(false))
			if m.activeTab == tabHistory {
				cmds = append(cmds, m.loadRequests(true))
			}
			if m.detailID != "" && msg.ev.ID == m.detailID {
				cmds = append(cmds, m.loadDetail(m.detailID))
			}
		case "templates.updated":
			cmds = append(cmds, m.loadTemplates())
		case "settings.updated", "models.updated":
			cmds = append(cmds, m.loadSettings(), m.loadMeta())
		}
		return m, tea.Batch(cmds...)

	case sseClosedMsg:
		m.connected = false
		m.sseEvents = nil
		m.sseErrc = nil
		if m.disableSSE {
			return m, nil
		}
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return sseReconnectMsg{} })

	case sseReconnectMsg:
		if m.disableSSE || m.sseEvents != nil {
			return m, nil
		}
		return m, m.startSSE()

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		if m.sseCancel != nil {
			m.sseCancel()
		}
		return m, tea.Quit
	}

	if m.selection.active() {
		switch {
		case msg.String() == "y":
			return m, m.copySelectionCmd()
		case msg.Type == tea.KeyEsc:
			m.clearSelection()
			return m, nil
		default:
			m.clearSelection()
		}
	}

	if m.showHelp {
		if msg.String() == "?" || msg.Type == tea.KeyEsc || msg.String() == "q" {
			m.showHelp = false
		}
		return m, nil
	}

	if m.toolModal.open {
		return m.handleToolModalKey(msg)
	}
	if m.errorModal.open {
		return m.handleErrorModalKey(msg)
	}
	if m.tplPicking {
		return m.handleTemplatePickerKey(msg)
	}
	if m.tplEditing {
		return m.handleTemplateEditorKey(msg)
	}
	if m.modelEditing {
		return m.handleModelEditorKey(msg)
	}
	if m.apiKeyEditing {
		return m.handleAPIKeyEditorKey(msg)
	}
	if m.timeoutEditing {
		return m.handleTimeoutEditorKey(msg)
	}
	if m.snippetOpen {
		return m.handleSnippetModalKey(msg)
	}
	if m.exportOpen {
		return m.handleExportModalKey(msg)
	}
	if m.imageViewerOpen {
		return m.handleImageViewerKey(msg)
	}
	if m.filtering {
		return m.handleFilterKey(msg)
	}
	if m.composing && m.activeTab == tabQueue {
		return m.handleComposerKey(msg)
	}

	switch msg.String() {
	case "q":
		if m.sseCancel != nil {
			m.sseCancel()
		}
		return m, tea.Quit
	case "?":
		m.showHelp = true
		return m, nil
	case "1":
		return m, m.switchTab(tabQueue)
	case "2":
		return m, m.switchTab(tabHistory)
	case "3":
		return m, m.switchTab(tabTemplates)
	case "4":
		return m, m.switchTab(tabSettings)
	}

	switch m.activeTab {
	case tabQueue:
		return m.handleQueueKey(msg)
	case tabHistory:
		return m.handleHistoryKey(msg)
	case tabTemplates:
		return m.handleTemplatesKey(msg)
	case tabSettings:
		return m.handleSettingsKey(msg)
	}
	return m, nil
}

func (m *Model) switchTab(tab int) tea.Cmd {
	if m.activeTab == tab {
		return nil
	}
	m.clearSelection()
	m.activeTab = tab
	m.composing = false
	m.detailFocus = false
	m.imageViewerOpen = false
	m.composer.Blur()
	m.detail = nil
	m.detailID = ""
	m.refreshViewport()
	switch tab {
	case tabQueue:
		return tea.Batch(m.loadRequests(false), m.ensureSelectedDetail())
	case tabHistory:
		return tea.Batch(m.loadRequests(true), m.ensureSelectedDetail())
	case tabTemplates:
		return m.loadTemplates()
	case tabSettings:
		return m.loadSettings()
	}
	return nil
}

func (m *Model) hasModalOpen() bool {
	return m.showHelp || m.errorModal.open || m.toolModal.open ||
		m.tplPicking || m.tplEditing || m.modelEditing ||
		m.apiKeyEditing || m.timeoutEditing || m.snippetOpen || m.exportOpen || m.imageViewerOpen
}

func (m *Model) handleDetailScrollKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "j", "down":
		m.viewport.LineDown(1)
	case "k", "up":
		m.viewport.LineUp(1)
	case "ctrl+d", "pgdown", " ":
		m.viewport.HalfViewDown()
	case "ctrl+u", "pgup":
		m.viewport.HalfViewUp()
	case "g", "home":
		m.viewport.GotoTop()
	case "G", "end":
		m.viewport.GotoBottom()
	case "tab", "esc", "h", "left":
		m.detailFocus = false
	default:
		return false
	}
	return true
}

func (m *Model) handleQueueKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detailFocus && m.handleDetailScrollKey(msg) {
		return m, nil
	}
	switch msg.String() {
	case "tab", "l", "right":
		if m.selectedItem() != nil {
			m.detailFocus = true
		}
		return m, nil
	case "j", "down":
		if len(m.pending) > 0 && m.pendingIdx < len(m.pending)-1 {
			m.pendingIdx++
			return m, m.ensureSelectedDetail()
		}
	case "k", "up":
		if m.pendingIdx > 0 {
			m.pendingIdx--
			return m, m.ensureSelectedDetail()
		}
	case "enter", "i":
		sel := m.selectedItem()
		if sel == nil {
			return m, nil
		}
		m.detailFocus = false
		m.composing = true
		m.composer.Focus()
		m.syncComposerToSelected()
		return m, tea.Batch(m.claimCmd(sel.ID), textarea.Blink)
	case "T":
		if m.selectedItem() == nil {
			return m, nil
		}
		if len(m.templates) == 0 {
			return m, m.setToast("No templates yet (press 3 to create one)", true)
		}
		m.tplPicking = true
		m.tplPickIdx = clampIdx(m.tplPickIdx, len(m.templates))
	case "t":
		return m, m.openToolModal()
	case "e":
		return m, m.openErrorModal()
	case "m":
		return m, m.cycleStreamMode()
	case "a":
		return m, m.acceptSuggestion()
	case "G":
		return m, m.generateResponseSkeleton()
	case "r":
		m.clearSelection()
		m.showRaw = !m.showRaw
		m.refreshViewport()
	case "y":
		return m, m.copyDetailCmd()
	case "v":
		return m, m.openImageViewer()
	case "o":
		return m, m.openImageCmd()
	case "c":
		if sel := m.selectedItem(); sel != nil {
			return m, m.claimCmd(sel.ID)
		}
	case "d":
		if sel := m.selectedItem(); sel != nil {
			return m, m.discardCmd(sel.ID)
		}
	case "x":
		if sel := m.selectedItem(); sel != nil {
			return m, m.timeoutCmd(sel.ID)
		}
	case "/":
		m.filtering = true
		m.filterInput.SetValue(m.pendingFilter)
		m.filterInput.Focus()
		return m, textinput.Blink
	case "esc":
		if m.pendingFilter != "" {
			m.pendingFilter = ""
			return m, m.loadRequests(false)
		}
	case "J":
		m.viewport.LineDown(3)
	case "K":
		m.viewport.LineUp(3)
	case "pgdown", "ctrl+d":
		m.viewport.HalfViewDown()
	case "pgup", "ctrl+u":
		m.viewport.HalfViewUp()
	}
	return m, nil
}

func (m *Model) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detailFocus && m.handleDetailScrollKey(msg) {
		return m, nil
	}
	switch msg.String() {
	case "tab", "l", "right":
		if m.selectedItem() != nil {
			m.detailFocus = true
		}
		return m, nil
	case "j", "down":
		if len(m.history) > 0 && m.historyIdx < len(m.history)-1 {
			m.historyIdx++
			return m, m.ensureSelectedDetail()
		}
	case "k", "up":
		if m.historyIdx > 0 {
			m.historyIdx--
			return m, m.ensureSelectedDetail()
		}
	case "r":
		m.clearSelection()
		m.showRaw = !m.showRaw
		m.refreshViewport()
	case "y":
		return m, m.copyDetailCmd()
	case "v":
		return m, m.openImageViewer()
	case "o":
		return m, m.openImageCmd()
	case "E":
		return m, m.openExportModal()
	case "f":
		return m, m.resendSelectedCmd()
	case "R":
		if sel := m.selectedItem(); sel != nil {
			return m, m.requeueCmd(sel.ID)
		}
	case "/":
		m.filtering = true
		m.filterInput.SetValue(m.historyFilter)
		m.filterInput.Focus()
		return m, textinput.Blink
	case "esc":
		if m.historyFilter != "" {
			m.historyFilter = ""
			return m, m.loadRequests(true)
		}
	case "J":
		m.viewport.LineDown(3)
	case "K":
		m.viewport.LineUp(3)
	case "pgdown", "ctrl+d":
		m.viewport.HalfViewDown()
	case "pgup", "ctrl+u":
		m.viewport.HalfViewUp()
	}
	return m, nil
}

func (m *Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.filtering = false
		m.filterInput.Blur()
		if m.activeTab == tabQueue {
			m.pendingFilter = ""
			return m, m.loadRequests(false)
		}
		m.historyFilter = ""
		return m, m.loadRequests(true)
	case tea.KeyEnter:
		m.filtering = false
		m.filterInput.Blur()
		val := strings.TrimSpace(m.filterInput.Value())
		if m.activeTab == tabQueue {
			m.pendingFilter = val
			return m, m.loadRequests(false)
		}
		m.historyFilter = val
		return m, m.loadRequests(true)
	}
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	return m, cmd
}

func (m *Model) handleComposerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyEsc {
		if sel := m.selectedItem(); sel != nil {
			m.drafts[sel.ID] = m.composer.Value()
		}
		m.composing = false
		m.composer.Blur()
		return m, nil
	}
	if msg.Type == tea.KeyCtrlS || (msg.Type == tea.KeyEnter && msg.Alt) {
		return m, m.submitComposer()
	}
	if msg.Type == tea.KeyCtrlT {
		if len(m.templates) == 0 {
			return m, m.setToast("No templates yet (press 3 to create one)", true)
		}
		m.tplPicking = true
		m.tplPickIdx = clampIdx(m.tplPickIdx, len(m.templates))
		return m, nil
	}
	if msg.Type == tea.KeyCtrlG {
		return m, m.generateResponseSkeleton()
	}

	var cmd tea.Cmd
	m.composer, cmd = m.composer.Update(msg)

	sel := m.selectedItem()
	if sel == nil {
		return m, cmd
	}
	val := m.composer.Value()
	if m.isLiveWordChunk(sel) {
		deltas, tail := LockWords(val)
		if len(deltas) > 0 {
			m.composer.SetValue(tail)
			m.composer.CursorEnd()
			for _, d := range deltas {
				m.locked[sel.ID] += d
				m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: sel.ID, text: d})
			}
			m.drafts[sel.ID] = tail
			return m, tea.Batch(cmd, m.flushDeltaQueue())
		}
	} else if m.isLiveCharChunk(sel) {
		return m, tea.Batch(cmd, m.syncAndFlushCharChunk(sel.ID, val))
	}
	m.drafts[sel.ID] = val
	return m, cmd
}

func (m *Model) handleTemplatePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.tplPicking = false
	case "j", "down":
		if m.tplPickIdx < len(m.templates)-1 {
			m.tplPickIdx++
		}
	case "k", "up":
		if m.tplPickIdx > 0 {
			m.tplPickIdx--
		}
	case "enter":
		m.tplPicking = false
		if len(m.templates) == 0 {
			return m, nil
		}
		tpl := m.templates[m.tplPickIdx]
		sel := m.selectedItem()
		if sel == nil {
			return m, nil
		}
		cur := m.drafts[sel.ID]
		if m.composing {
			cur = m.composer.Value()
		}
		next := cur
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += tpl.Body
		var cmds []tea.Cmd
		if m.isLiveWordChunk(sel) {
			deltas, tail := LockWords(next)
			for _, d := range deltas {
				m.locked[sel.ID] += d
				m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: sel.ID, text: d})
			}
			next = tail
			if len(deltas) > 0 {
				cmds = append(cmds, m.flushDeltaQueue())
			}
		} else if m.isLiveCharChunk(sel) {
			if c := m.syncAndFlushCharChunk(sel.ID, next); c != nil {
				cmds = append(cmds, c)
			}
			next = m.drafts[sel.ID]
		}
		m.drafts[sel.ID] = next
		m.composing = true
		m.composer.Focus()
		m.composer.SetValue(next)
		m.composer.CursorEnd()
		cmds = append(cmds, textarea.Blink)
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

func (m *Model) handleTemplatesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		if m.tplIdx < len(m.templates)-1 {
			m.tplIdx++
		}
	case "k", "up":
		if m.tplIdx > 0 {
			m.tplIdx--
		}
	case "n":
		m.tplEditing = true
		m.tplFocusBody = false
		m.tplNameInput.SetValue("")
		m.tplBodyInput.SetValue("")
		m.tplNameInput.Focus()
		m.tplBodyInput.Blur()
		return m, textinput.Blink
	case "e", "enter":
		if len(m.templates) == 0 {
			return m, nil
		}
		t := m.templates[m.tplIdx]
		m.tplEditing = true
		m.tplFocusBody = true
		m.tplNameInput.SetValue(t.Name)
		m.tplBodyInput.SetValue(t.Body)
		m.tplNameInput.Blur()
		m.tplBodyInput.Focus()
		return m, textarea.Blink
	case "d":
		if len(m.templates) == 0 {
			return m, nil
		}
		name := m.templates[m.tplIdx].Name
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			err := c.DeleteTemplate(ctx, name)
			return actionDoneMsg{toast: "Deleted template " + name, err: err, reloadTemplates: err == nil}
		}
	}
	return m, nil
}

func (m *Model) handleTemplateEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.tplEditing = false
		return m, nil
	case tea.KeyTab:
		m.tplFocusBody = !m.tplFocusBody
		if m.tplFocusBody {
			m.tplNameInput.Blur()
			m.tplBodyInput.Focus()
			return m, textarea.Blink
		}
		m.tplBodyInput.Blur()
		m.tplNameInput.Focus()
		return m, textinput.Blink
	case tea.KeyCtrlS:
		name := strings.TrimSpace(m.tplNameInput.Value())
		body := m.tplBodyInput.Value()
		if name == "" {
			return m, m.setToast("Template name is required", true)
		}
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			return templateSavedMsg{name: name, err: c.SaveTemplate(ctx, name, body)}
		}
	}
	var cmd tea.Cmd
	if m.tplFocusBody {
		m.tplBodyInput, cmd = m.tplBodyInput.Update(msg)
	} else {
		m.tplNameInput, cmd = m.tplNameInput.Update(msg)
	}
	return m, cmd
}

func nextStreamMode(cur string) string {
	switch cur {
	case openai.ModeWordChunk:
		return openai.ModeCharChunk
	case openai.ModeCharChunk:
		return openai.ModeOnce
	default:
		return openai.ModeWordChunk
	}
}

func nextDelayPreset(cur int) int {
	for _, v := range []int{0, 150, 300, 500, 1000} {
		if cur < v {
			return v
		}
	}
	return 0
}

func nextCharGracePreset(cur int) int {
	for _, v := range []int{0, 150, 250, 350, 500, 1000} {
		if cur < v {
			return v
		}
	}
	return 0
}

func (m *Model) cycleStreamMode() tea.Cmd {
	cur := m.settings.StreamMode
	sel := m.selectedItem()
	if m.activeTab == tabQueue && sel != nil && sel.Stream {
		cur = m.effectiveStreamMode(sel)
	}
	nextMode := nextStreamMode(cur)
	next := m.settings
	next.StreamMode = nextMode
	m.settings = next
	for _, it := range m.pending {
		m.modeOverrides[it.ID] = nextMode
		if nextMode != openai.ModeCharChunk {
			delete(m.charBufs, it.ID)
			m.charSeq[it.ID]++
		}
	}
	toast := fmt.Sprintf("Stream mode: %s", nextMode)
	if nextMode == openai.ModeCharChunk {
		toast = fmt.Sprintf("Stream mode: char-chunk (grace %dms · 4 then g to change)", next.CharGraceMS)
	}
	if m.activeTab == tabQueue && sel != nil && !sel.Stream {
		toast = fmt.Sprintf("Default stream mode: %s (current request is non-stream)", nextMode)
	}
	return m.saveSettingsWithToastCmd(next, toast)
}

func (m *Model) handleSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "m", " ", "enter":
		return m, m.cycleStreamMode()
	case "+", "=":
		next := m.settings
		next.ChunkDelayMS = min(10000, next.ChunkDelayMS+25)
		return m, m.saveSettingsCmd(next)
	case "-", "_":
		next := m.settings
		next.ChunkDelayMS = max(0, next.ChunkDelayMS-25)
		return m, m.saveSettingsCmd(next)
	case "D":
		next := m.settings
		next.ChunkDelayMS = nextDelayPreset(next.ChunkDelayMS)
		return m, m.saveSettingsCmd(next)
	case "g":
		next := m.settings
		next.CharGraceMS = nextCharGracePreset(next.CharGraceMS)
		return m, m.saveSettingsCmd(next)
	case "t":
		m.timeoutEditing = true
		m.timeoutInput.SetValue(strconv.Itoa(m.settings.RequestTimeoutS))
		m.timeoutInput.CursorEnd()
		m.timeoutInput.Focus()
		return m, textinput.Blink
	case "p":
		next := m.settings
		next.Theme = nextThemeName(next.Theme)
		m.theme = newThemeByName(next.Theme)
		return m, m.saveSettingsCmd(next)
	case "b":
		next := m.settings
		next.Bell = !next.Bell
		return m, m.saveSettingsCmd(next)
	case "u":
		next := m.settings
		next.RulesPaused = !next.RulesPaused
		return m, m.saveSettingsCmd(next)
	case "R":
		return m, m.reloadRulesCmd()
	case "c":
		m.snippetOpen = true
		return m, nil
	case "a":
		m.apiKeyEditing = true
		m.apiKeyInput.SetValue(m.settings.APIKey)
		m.apiKeyInput.CursorEnd()
		m.apiKeyInput.Focus()
		return m, textinput.Blink
	case "v":
		m.showAPIKey = !m.showAPIKey
	case "Y":
		if strings.TrimSpace(m.settings.APIKey) == "" {
			return m, m.setToast("No API key configured", true)
		}
		if err := copyClipboard(m.settings.APIKey); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, m.setToast("Copied API key to clipboard", false)
	case "j", "down":
		if m.settingsIdx < len(m.models)-1 {
			m.settingsIdx++
		}
	case "k", "up":
		if m.settingsIdx > 0 {
			m.settingsIdx--
		}
	case "n":
		m.modelEditing = true
		m.modelAdding = true
		m.modelFocusDesc = false
		m.modelIDInput.SetValue("")
		m.modelDescInput.SetValue("")
		m.modelIDInput.Focus()
		m.modelDescInput.Blur()
		return m, textinput.Blink
	case "e":
		if len(m.models) == 0 {
			return m, nil
		}
		entry := m.models[m.settingsIdx]
		m.modelEditing = true
		m.modelAdding = false
		m.modelFocusDesc = true
		m.modelIDInput.SetValue(entry.ID)
		m.modelDescInput.SetValue(entry.Description)
		m.modelIDInput.Blur()
		m.modelDescInput.Focus()
		return m, textinput.Blink
	case "d":
		if len(m.models) == 0 {
			return m, nil
		}
		id := m.models[m.settingsIdx].ID
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			err := c.DeleteModel(ctx, id)
			if err != nil {
				if apiErr, ok := err.(*client.Error); ok && apiErr.Status == 404 {
					err = fmt.Errorf("cannot delete %s (defined in models.json)", id)
				}
			}
			return modelSavedMsg{err: err}
		}
	}
	return m, nil
}

func (m *Model) handleModelEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.modelEditing = false
		return m, nil
	case tea.KeyTab:
		if m.modelAdding {
			m.modelFocusDesc = !m.modelFocusDesc
			if m.modelFocusDesc {
				m.modelIDInput.Blur()
				m.modelDescInput.Focus()
				return m, textarea.Blink
			}
			m.modelDescInput.Blur()
			m.modelIDInput.Focus()
			return m, textinput.Blink
		}
	case tea.KeyCtrlS, tea.KeyEnter:
		if msg.Type == tea.KeyEnter && m.modelAdding && !m.modelFocusDesc {
			m.modelFocusDesc = true
			m.modelIDInput.Blur()
			m.modelDescInput.Focus()
			return m, textinput.Blink
		}
		id := strings.TrimSpace(m.modelIDInput.Value())
		desc := strings.TrimSpace(m.modelDescInput.Value())
		if id == "" {
			return m, m.setToast("Model ID is required", true)
		}
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			return modelSavedMsg{err: c.SaveModel(ctx, id, desc, nil)}
		}
	}
	var cmd tea.Cmd
	if m.modelFocusDesc || !m.modelAdding {
		m.modelDescInput, cmd = m.modelDescInput.Update(msg)
	} else {
		m.modelIDInput, cmd = m.modelIDInput.Update(msg)
	}
	return m, cmd
}

func (m *Model) handleAPIKeyEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.apiKeyEditing = false
		m.apiKeyInput.Blur()
		return m, nil
	case tea.KeyCtrlG:
		m.apiKeyInput.SetValue("sk-humangpt-" + openai.RandomHex(12))
		m.apiKeyInput.CursorEnd()
		return m, nil
	case tea.KeyEnter, tea.KeyCtrlS:
		m.apiKeyEditing = false
		m.apiKeyInput.Blur()
		next := m.settings
		next.APIKey = strings.TrimSpace(m.apiKeyInput.Value())
		return m, m.saveSettingsCmd(next)
	}
	var cmd tea.Cmd
	m.apiKeyInput, cmd = m.apiKeyInput.Update(msg)
	return m, cmd
}

func (m *Model) handleTimeoutEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.timeoutEditing = false
		m.timeoutInput.Blur()
		return m, nil
	case tea.KeyEnter, tea.KeyCtrlS:
		val, err := strconv.Atoi(strings.TrimSpace(m.timeoutInput.Value()))
		if err != nil || val < 0 || val > 86400 {
			return m, m.setToast("Timeout must be between 0 and 86400 seconds", true)
		}
		m.timeoutEditing = false
		m.timeoutInput.Blur()
		next := m.settings
		next.RequestTimeoutS = val
		return m, m.saveSettingsCmd(next)
	}
	var cmd tea.Cmd
	m.timeoutInput, cmd = m.timeoutInput.Update(msg)
	return m, cmd
}

func (m *Model) handleSnippetModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "enter":
		m.snippetOpen = false
	case "1", "y":
		py, _ := m.buildQuickSnippets()
		if err := copyClipboard(py); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		m.snippetOpen = false
		return m, m.setToast("Copied Python SDK snippet", false)
	case "2":
		_, curlCmd := m.buildQuickSnippets()
		if err := copyClipboard(curlCmd); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		m.snippetOpen = false
		return m, m.setToast("Copied curl command", false)
	}
	return m, nil
}

func (m *Model) openExportModal() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	if len(m.detail.Answer) == 0 || string(m.detail.Answer) == "null" {
		return m.setToast("Only answered requests can be exported", true)
	}
	m.exportOpen = true
	return nil
}

func (m *Model) exportRulePath() string {
	if m.meta != nil && strings.TrimSpace(m.meta.RulesFile) != "" {
		return m.meta.RulesFile
	}
	return "humangpt-rules.yaml"
}

func (m *Model) exportFixtureDir() string {
	if m.meta != nil && strings.TrimSpace(m.meta.RecordDir) != "" {
		return m.meta.RecordDir
	}
	return "fixtures"
}

func (m *Model) handleExportModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.exportOpen = false
	case "1", "y":
		yamlText, err := BuildYAMLRuleFromDetail(m.detail)
		if err != nil {
			m.exportOpen = false
			return m, m.setToast(err.Error(), true)
		}
		m.exportOpen = false
		if err := copyClipboard(yamlText); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, m.setToast("Copied YAML rule to clipboard", false)
	case "2":
		if m.detail == nil {
			m.exportOpen = false
			return m, m.setToast("No request selected", true)
		}
		id := m.detail.Request.ID
		target := m.exportRulePath()
		m.exportOpen = false
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			res, err := c.ExportRule(ctx, id, target)
			if err != nil {
				return actionDoneMsg{err: err}
			}
			msg := "Saved rule to " + res.Path
			if res.Reloaded {
				msg += " (reloaded)"
			}
			return actionDoneMsg{toast: msg, refresh: res.Reloaded}
		}
	case "3":
		if m.detail == nil {
			m.exportOpen = false
			return m, m.setToast("No request selected", true)
		}
		id := m.detail.Request.ID
		dir := m.exportFixtureDir()
		m.exportOpen = false
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			savedDir, err := c.ExportFixture(ctx, id, dir)
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{toast: "Saved replay fixture to " + savedDir}
		}
	}
	return m, nil
}

// ---------------------------------------------------------------- actions & sync

func (m *Model) now() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

func (m *Model) applyThemeFromSettings() {
	if m.settings.Theme != "" && m.settings.Theme != m.theme.name {
		m.theme = newThemeByName(m.settings.Theme)
	}
}

func (m *Model) effectiveStreamMode(item *client.RequestItem) string {
	if item == nil {
		return ""
	}
	if ov, ok := m.modeOverrides[item.ID]; ok && openai.ValidMode(ov) {
		return ov
	}
	return item.StreamMode
}

func (m *Model) isLiveWordChunk(item *client.RequestItem) bool {
	return item != nil && item.Stream && m.effectiveStreamMode(item) == openai.ModeWordChunk
}

func (m *Model) isLiveCharChunk(item *client.RequestItem) bool {
	return item != nil && item.Stream && m.effectiveStreamMode(item) == openai.ModeCharChunk
}

func (m *Model) syncAndFlushCharChunk(id, val string) tea.Cmd {
	buf := m.charBufs[id]
	if buf == nil {
		buf = &CharBuffer{}
		m.charBufs[id] = buf
	}
	buf.Sync(val, m.now())
	return m.flushCharBuffer(id)
}

func (m *Model) flushCharBuffer(id string) tea.Cmd {
	buf := m.charBufs[id]
	if buf == nil {
		return nil
	}
	delay := time.Duration(m.settings.CharGraceMS) * time.Millisecond
	locked, rem, nextDue := buf.Flush(m.now(), delay)
	var cmds []tea.Cmd
	if locked != "" {
		m.locked[id] += locked
		m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: id, text: locked})
		m.drafts[id] = rem
		if sel := m.selectedItem(); sel != nil && sel.ID == id {
			m.composer.SetValue(rem)
			m.composer.CursorEnd()
		}
		if cmd := m.flushDeltaQueue(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	} else {
		m.drafts[id] = buf.Remaining()
	}
	if nextDue > 0 {
		m.charSeq[id]++
		seq := m.charSeq[id]
		cmds = append(cmds, tea.Tick(nextDue, func(time.Time) tea.Msg {
			return charFlushMsg{requestID: id, seq: seq}
		}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) selectedItem() *client.RequestItem {
	if m.activeTab == tabHistory {
		if m.historyIdx >= 0 && m.historyIdx < len(m.history) {
			return &m.history[m.historyIdx]
		}
		return nil
	}
	if m.activeTab == tabQueue {
		if m.pendingIdx >= 0 && m.pendingIdx < len(m.pending) {
			return &m.pending[m.pendingIdx]
		}
	}
	return nil
}

func (m *Model) ensureSelectedDetail() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		m.clearSelection()
		m.detail = nil
		m.detailID = ""
		m.refreshViewport()
		return nil
	}
	if m.detailID == sel.ID && m.detail != nil {
		return nil
	}
	m.syncComposerToSelected()
	return m.loadDetail(sel.ID)
}

func (m *Model) syncComposerToSelected() {
	sel := m.selectedItem()
	if sel == nil {
		m.composer.SetValue("")
		return
	}
	draft := m.drafts[sel.ID]
	if m.composer.Value() != draft {
		m.composer.SetValue(draft)
		m.composer.CursorEnd()
	}
}

func (m *Model) flushDeltaQueue() tea.Cmd {
	if m.deltaInFlight || len(m.deltaQueue) == 0 {
		return nil
	}
	work := m.deltaQueue[0]
	m.deltaQueue = m.deltaQueue[1:]
	m.deltaInFlight = true
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		return deltaDoneMsg{requestID: work.requestID, err: c.Delta(ctx, work.requestID, work.text)}
	}
}

func (m *Model) dropQueuedFor(requestID string) {
	kept := m.deltaQueue[:0]
	for _, w := range m.deltaQueue {
		if w.requestID != requestID {
			kept = append(kept, w)
		}
	}
	m.deltaQueue = kept
	delete(m.charBufs, requestID)
	m.charSeq[requestID]++
	if m.pendingSubmit != nil && m.pendingSubmit.requestID == requestID {
		m.pendingSubmit = nil
		m.submitting = false
	}
}

func (m *Model) generateResponseSkeleton() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	if m.detail == nil || m.detail.Request.ID != sel.ID {
		return m.setToast("Loading request...", false)
	}
	rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat)
	if rf.Kind == "" {
		return m.setToast("Request has no response_format schema", true)
	}
	skel := "{\n  \n}"
	if rf.Kind == "json_schema" {
		gen, err := schema.GenerateJSON(rf.Schema, true)
		if err != nil {
			return m.setToast(err.Error(), true)
		}
		skel = gen
	}
	m.drafts[sel.ID] = skel
	m.composing = true
	m.composer.Focus()
	m.composer.SetValue(skel)
	m.composer.CursorEnd()
	return tea.Batch(textarea.Blink, m.setToast("Generated JSON skeleton", false))
}

func (m *Model) submitComposer() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil || m.submitting {
		return nil
	}
	tail := m.composer.Value()
	text := m.locked[sel.ID] + tail
	if m.isLiveWordChunk(sel) {
		text = m.locked[sel.ID] + FinishTail(tail)
	} else if m.isLiveCharChunk(sel) {
		text = m.locked[sel.ID] + tail
		delete(m.charBufs, sel.ID)
		m.charSeq[sel.ID]++
	}

	staged := m.stagedCalls[sel.ID]
	if m.detail != nil && m.detail.Request.ID == sel.ID {
		choice := openai.ParseToolChoice(m.detail.Summary.ToolChoice)
		if len(staged) == 0 {
			if choice.Mode == openai.ToolChoiceRequired || choice.Mode == openai.ToolChoiceSpecific {
				return m.setToast("Tool call required (press t to add one)", true)
			}
			rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat)
			if rf.Kind == "json_object" && !json.Valid([]byte(strings.TrimSpace(text))) {
				return m.setToast("Response must be valid JSON (response_format: json_object)", true)
			}
			if rf.Kind == "json_schema" {
				if errs := schema.Validate(rf.Schema, text); len(errs) > 0 {
					return m.setToast("Schema error: "+errs[0], true)
				}
			}
		} else if choice.Mode == openai.ToolChoiceSpecific {
			matched := false
			for _, c := range staged {
				if c.Name == choice.ForcedTool {
					matched = true
					break
				}
			}
			if !matched {
				return m.setToast("tool_choice requires "+choice.ForcedTool, true)
			}
		}
	}

	mode := m.effectiveStreamMode(sel)
	m.submitting = true
	m.composing = false
	m.composer.Blur()

	if m.deltaInFlight || len(m.deltaQueue) > 0 {
		m.pendingSubmit = &submitWork{
			requestID:  sel.ID,
			text:       text,
			toolCalls:  append([]openai.ToolCall(nil), staged...),
			streamMode: mode,
		}
		return nil
	}
	return m.sendAnswer(sel.ID, text, staged, mode)
}

func (m *Model) sendAnswer(id, text string, calls []openai.ToolCall, streamMode string) tea.Cmd {
	inputs := make([]client.ToolCallInput, 0, len(calls))
	for _, tc := range calls {
		inputs = append(inputs, client.ToolCallInput{
			ID:        tc.ID,
			Name:      tc.Name,
			Arguments: json.RawMessage(tc.Arguments),
		})
	}
	return m.sendAnswerInput(id, client.AnswerInput{
		Text:       text,
		ToolCalls:  inputs,
		StreamMode: streamMode,
	}, fmt.Sprintf("Answered %s", shortID(id)))
}

func (m *Model) sendAnswerInput(id string, in client.AnswerInput, toast string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Answer(ctx, id, in)
		return actionDoneMsg{toast: toast, err: err, refresh: true, clearID: id}
	}
}

func (m *Model) injectErrorCmd(id string, in client.ErrorInput, toast string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.InjectError(ctx, id, in)
		return actionDoneMsg{toast: toast, err: err, refresh: true, clearID: id}
	}
}

func (m *Model) acceptSuggestion() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	if m.detail == nil || m.detail.Request.ID != sel.ID {
		return m.setToast("Loading request...", false)
	}
	sug := m.detail.Suggestion
	if sug == nil {
		return m.setToast("No rule suggestion for this request", true)
	}
	if sug.Error != nil {
		m.dropQueuedFor(sel.ID)
		return m.injectErrorCmd(sel.ID, *sug.Error, fmt.Sprintf("Injected %s", sug.RuleName))
	}
	if sug.Refusal != "" || sug.FinishReason == openai.FinishLength || sug.FinishReason == openai.FinishContentFilter {
		m.dropQueuedFor(sel.ID)
		return m.sendAnswerInput(sel.ID, client.AnswerInput{
			Text:         sug.Text,
			Refusal:      sug.Refusal,
			FinishReason: sug.FinishReason,
		}, fmt.Sprintf("Sent rule %s to %s", sug.RuleName, shortID(sel.ID)))
	}
	if len(sug.ToolCalls) > 0 {
		m.stagedCalls[sel.ID] = append([]openai.ToolCall(nil), sug.ToolCalls...)
	}
	m.drafts[sel.ID] = sug.Text
	m.syncComposerToSelected()
	m.composing = true
	m.composer.Focus()
	return tea.Batch(
		m.claimCmd(sel.ID),
		textarea.Blink,
		m.setToast(fmt.Sprintf("Loaded rule %q (Ctrl+S to send)", sug.RuleName), false),
	)
}

func (m *Model) claimCmd(id string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Claim(ctx, id)
		return actionDoneMsg{err: err, refresh: err == nil}
	}
}

func (m *Model) discardCmd(id string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Discard(ctx, id)
		return actionDoneMsg{toast: fmt.Sprintf("Discarded %s", shortID(id)), err: err, refresh: true, clearID: id}
	}
}

func (m *Model) timeoutCmd(id string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Timeout(ctx, id)
		return actionDoneMsg{toast: fmt.Sprintf("Timed out %s", shortID(id)), err: err, refresh: true, clearID: id}
	}
}

func (m *Model) requeueCmd(id string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Requeue(ctx, id)
		return actionDoneMsg{toast: fmt.Sprintf("Returned %s to queue", shortID(id)), err: err, refresh: true}
	}
}

func (m *Model) saveSettingsCmd(s client.Settings) tea.Cmd {
	return m.saveSettingsWithToastCmd(s, "")
}

func (m *Model) saveSettingsWithToastCmd(s client.Settings, toast string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		saved, err := c.PutSettings(ctx, s)
		return settingsSavedMsg{settings: saved, toast: toast, err: err}
	}
}

func (m *Model) reloadRulesCmd() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		total, auto, err := c.ReloadRules(ctx)
		return rulesReloadedMsg{rules: total, auto: auto, err: err}
	}
}

func (m *Model) copyDetailCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	text := copyRequestDetailText(m.detail, m.showRaw)
	if err := copyClipboard(text); err != nil {
		return m.setToast(err.Error(), true)
	}
	return m.setToast("Copied to clipboard", false)
}

type requestImage struct {
	Role   string
	MsgIdx int
	URL    string
}

func allRequestImages(d *client.RequestDetail) []requestImage {
	if d == nil {
		return nil
	}
	var out []requestImage
	for i, msg := range d.Summary.Messages {
		for _, img := range msg.Images {
			out = append(out, requestImage{Role: msg.Role, MsgIdx: i + 1, URL: img})
		}
	}
	return out
}

func (m *Model) openImageViewer() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		return m.setToast("No images in this request", true)
	}
	m.imageViewerOpen = true
	m.imageViewerIdx = 0
	return nil
}

func (m *Model) handleImageViewerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		m.imageViewerOpen = false
		return m, nil
	}
	switch msg.String() {
	case "esc", "v", "q":
		m.imageViewerOpen = false
	case "left", "h", "k", "up":
		m.imageViewerIdx = (m.imageViewerIdx - 1 + len(imgs)) % len(imgs)
	case "right", "l", "j", "down":
		m.imageViewerIdx = (m.imageViewerIdx + 1) % len(imgs)
	case "o":
		idx := clampIdx(m.imageViewerIdx, len(imgs))
		return m, m.openImageURLCmd(imgs[idx].URL)
	}
	return m, nil
}

func (m *Model) openImageCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		return m.setToast("No images in this request", true)
	}
	return m.openImageURLCmd(imgs[0].URL)
}

func (m *Model) openImageURLCmd(imgURL string) tea.Cmd {
	target := imgURL
	if strings.HasPrefix(imgURL, "data:image/") {
		path, err := SaveInlineImageTemp(imgURL)
		if err != nil {
			return m.setToast(err.Error(), true)
		}
		target = path
	}
	if err := openExternal(target); err != nil {
		return m.setToast(err.Error(), true)
	}
	return m.setToast("Opened image in external viewer", false)
}

func (m *Model) resendSelectedCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	c, base := m.client, m.ctx
	endpoint := m.detail.Request.Endpoint
	body := append([]byte(nil), m.detail.Body...)
	apiKey := m.settings.APIKey
	id := m.detail.Request.ID
	return func() tea.Msg {
		go func() {
			bg := context.Background()
			if base != nil {
				bg = base
			}
			ctx, cancel := context.WithTimeout(bg, 5*time.Minute)
			defer cancel()
			_, _ = c.ResendRequest(ctx, endpoint, body, apiKey)
		}()
		time.Sleep(25 * time.Millisecond)
		return actionDoneMsg{toast: fmt.Sprintf("Resent %s to Queue (press 1)", shortID(id)), refresh: true}
	}
}

func clampIdx(idx, length int) int {
	if length <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= length {
		return length - 1
	}
	return idx
}

func shortID(id string) string {
	if len(id) > 10 {
		return id[:10]
	}
	return id
}
