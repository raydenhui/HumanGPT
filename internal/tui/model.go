package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/store"
)

const (
	tabQueue = iota
	tabHistory
	tabTemplates
	tabSettings
)

type modalKind int

const (
	modalNone modalKind = iota
	modalHelp
	modalTool
	modalError
	modalTplPicker
	modalTplEditor
	modalModelEditor
	modalAPIKey
	modalTimeout
	modalSnippet
	modalExport
	modalImageViewer
	modalConfirm
	modalReasoning
)

type confirmState struct {
	title      string
	detail     string
	confirmKey string
	run        func() tea.Cmd
}

type ageTickMsg struct{}

// Options configures the operator TUI.
type Options struct {
	Client       *client.Client
	ServerLabel  string
	DisableSSE   bool // skips the background SSE stream (used by deterministic tests)
	DisableMouse bool // disables terminal mouse cell motion capture
}

// Run launches the interactive Bubble Tea program and blocks until it exits.
func Run(ctx context.Context, opts Options) error {
	m := New(opts)
	m.ctx = ctx
	progOpts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithContext(ctx)}
	if !opts.DisableMouse {
		progOpts = append(progOpts, tea.WithMouseCellMotion())
	}
	p := tea.NewProgram(m, progOpts...)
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
	reasoning  string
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
	modal     modalKind
	connected bool
	meta      *client.Meta

	pending       []client.RequestItem
	pendingIdx    int
	pendingFilter string

	history       []client.RequestItem
	historyIdx    int
	historyFilter string
	historyStatus string
	historyLimit  int

	filtering   bool
	filterInput textinput.Model

	detail       *client.RequestDetail
	detailID     string
	detailFocus  bool
	showRaw      bool
	expandSystem bool
	expandTools  bool
	lastMsgLine  int
	viewport     viewport.Model

	composer         textarea.Model
	composing        bool
	composerExpanded bool
	drafts           map[string]string
	reasoningDrafts  map[string]string
	reasoningInput   textarea.Model
	reasoningReqID   string
	locked           map[string]string
	modeOverrides    map[string]string
	charBufs         map[string]*CharBuffer
	charSeq          map[string]int
	nowFunc          func() time.Time
	stagedCalls      map[string][]openai.ToolCall
	toolModal        toolModal
	errorModal       errorModal

	deltaQueue    []deltaWork
	deltaInFlight bool
	pendingSubmit *submitWork
	submitting    bool

	templates    []client.Template
	tplIdx       int
	tplPickIdx   int
	tplNameInput textinput.Model
	tplBodyInput textarea.Model
	tplFocusBody bool

	settings        client.Settings
	models          []client.ModelEntry
	settingsIdx     int
	modelAdding     bool
	modelIDInput    textinput.Model
	modelDescInput  textinput.Model
	modelPriceInput textinput.Model
	modelCtxInput   textinput.Model
	modelVision     bool
	modelToolUse    bool
	modelFieldIdx   int
	apiKeyInput     textinput.Model
	showAPIKey      bool
	timeoutInput    textinput.Model
	imageViewerIdx  int

	toast         string
	toastIsErr    bool
	toastSeq      int
	confirm       confirmState
	ageTickActive bool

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

	reasoningIn := textarea.New()
	reasoningIn.Placeholder = "Optional reasoning / thinking trace (Ctrl+S to save, Esc to cancel)"
	reasoningIn.ShowLineNumbers = false
	reasoningIn.Prompt = ""
	reasoningIn.CharLimit = 0
	reasoningIn.SetHeight(6)
	reasoningIn.SetWidth(56)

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
	modelID.Prompt = "ID:      "

	modelDesc := textinput.New()
	modelDesc.Placeholder = "Description"
	modelDesc.Prompt = "Desc:    "

	modelPrice := textinput.New()
	modelPrice.Placeholder = `Optional JSON (e.g. {"prompt":"0"})`
	modelPrice.Prompt = "Pricing: "

	modelCtx := textinput.New()
	modelCtx.Placeholder = "Max tokens (e.g. 128000)"
	modelCtx.Prompt = "Context: "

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
		ctx:             context.Background(),
		client:          opts.Client,
		serverLabel:     label,
		disableSSE:      opts.DisableSSE,
		theme:           newTheme(),
		width:           100,
		height:          30,
		historyLimit:    200,
		settings:        client.Settings{StreamMode: openai.ModeWordChunk, CharGraceMS: 250},
		filterInput:     filterIn,
		viewport:        vp,
		composer:        comp,
		drafts:          map[string]string{},
		reasoningDrafts: map[string]string{},
		reasoningInput:  reasoningIn,
		locked:          map[string]string{},
		modeOverrides:   map[string]string{},
		charBufs:        map[string]*CharBuffer{},
		charSeq:         map[string]int{},
		nowFunc:         time.Now,
		stagedCalls:     map[string][]openai.ToolCall{},
		tplNameInput:    tplName,
		tplBodyInput:    tplBody,
		modelIDInput:    modelID,
		modelDescInput:  modelDesc,
		modelPriceInput: modelPrice,
		modelCtxInput:   modelCtx,
		modelVision:     true,
		modelToolUse:    true,
		apiKeyInput:     apiKeyIn,
		timeoutInput:    timeoutIn,
		zones:           newZoneManager(),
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
	opts := client.ListOptions{
		Done:   done,
		Search: m.pendingFilter,
		Limit:  200,
	}
	if done {
		opts.Search = m.historyFilter
		opts.Status = m.historyStatus
		if m.historyLimit > 0 {
			opts.Limit = m.historyLimit
		}
	}
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		items, err := c.ListRequestsFiltered(ctx, opts)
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

	case ageTickMsg:
		m.ageTickActive = false
		return m, m.ensureAgeTick()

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
		var cmds []tea.Cmd
		if tick := m.ensureAgeTick(); tick != nil {
			cmds = append(cmds, tick)
		}
		if m.activeTab == tabQueue {
			if det := m.ensureSelectedDetail(); det != nil {
				cmds = append(cmds, det)
			}
		}
		return m, tea.Batch(cmds...)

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
			if len(m.detail.Summary.Messages) > 1 && m.lastMsgLine >= max(1, m.viewport.Height-2) {
				m.viewport.SetYOffset(max(0, m.lastMsgLine-1))
			} else {
				m.viewport.GotoTop()
			}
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
			return m, m.sendAnswer(sub.requestID, sub.text, sub.reasoning, sub.toolCalls, sub.streamMode)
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
		if msg.target == "composer" {
			content := strings.TrimSuffix(string(raw), "\n")
			if msg.requestID != "" {
				m.drafts[msg.requestID] = content
				if sel := m.selectedItem(); sel != nil && sel.ID == msg.requestID {
					m.composing = true
					m.composer.SetValue(content)
					m.composer.Focus()
					m.composer.CursorEnd()
				}
			} else {
				m.composing = true
				m.composer.SetValue(content)
				m.composer.Focus()
				m.composer.CursorEnd()
			}
			return m, m.setToast("Loaded reply from editor", false)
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
				delete(m.reasoningDrafts, msg.clearID)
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
		m.closeModal(modalTplEditor)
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
		m.closeModal(modalModelEditor)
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

	switch m.modal {
	case modalHelp:
		if msg.String() == "?" || msg.Type == tea.KeyEsc || msg.String() == "q" {
			m.modal = modalNone
		}
		return m, nil
	case modalTool:
		return m.handleToolModalKey(msg)
	case modalError:
		return m.handleErrorModalKey(msg)
	case modalTplPicker:
		return m.handleTemplatePickerKey(msg)
	case modalTplEditor:
		return m.handleTemplateEditorKey(msg)
	case modalModelEditor:
		return m.handleModelEditorKey(msg)
	case modalAPIKey:
		return m.handleAPIKeyEditorKey(msg)
	case modalTimeout:
		return m.handleTimeoutEditorKey(msg)
	case modalSnippet:
		return m.handleSnippetModalKey(msg)
	case modalExport:
		return m.handleExportModalKey(msg)
	case modalImageViewer:
		return m.handleImageViewerKey(msg)
	case modalConfirm:
		return m.handleConfirmModalKey(msg)
	case modalReasoning:
		return m.handleReasoningModalKey(msg)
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
		m.modal = modalHelp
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

func (m *Model) openReasoningModal() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil || sel.State != store.StatePending {
		return nil
	}
	m.clearSelection()
	m.reasoningReqID = sel.ID
	m.reasoningInput.SetWidth(max(24, min(70, m.width-14)))
	m.reasoningInput.SetHeight(max(4, min(10, m.height-12)))
	m.reasoningInput.SetValue(m.reasoningDrafts[sel.ID])
	m.reasoningInput.CursorEnd()
	m.composer.Blur()
	m.reasoningInput.Focus()
	m.modal = modalReasoning
	return textarea.Blink
}

func (m *Model) handleReasoningModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.reasoningInput.Blur()
		m.reasoningReqID = ""
		m.closeModal(modalReasoning)
		if m.composing {
			m.composer.Focus()
		}
		return m, nil
	case tea.KeyCtrlS:
		id := m.reasoningReqID
		if id == "" {
			if sel := m.selectedItem(); sel != nil {
				id = sel.ID
			}
		}
		val := strings.TrimSpace(m.reasoningInput.Value())
		if id != "" {
			if val == "" {
				delete(m.reasoningDrafts, id)
			} else {
				m.reasoningDrafts[id] = val
			}
		}
		m.reasoningInput.Blur()
		m.reasoningReqID = ""
		m.closeModal(modalReasoning)
		m.refreshViewport()
		if m.composing {
			m.composer.Focus()
		}
		if val == "" {
			return m, m.setToast("Cleared reasoning draft", false)
		}
		return m, m.setToast(fmt.Sprintf("Saved reasoning (%d chars)", len(val)), false)
	}
	var cmd tea.Cmd
	m.reasoningInput, cmd = m.reasoningInput.Update(msg)
	return m, cmd
}

func (m *Model) ensureAgeTick() tea.Cmd {
	if m.disableSSE || len(m.pending) == 0 || m.ageTickActive {
		return nil
	}
	m.ageTickActive = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return ageTickMsg{}
	})
}

func (m *Model) openConfirm(title, detail, confirmKey string, run func() tea.Cmd) {
	m.clearSelection()
	m.confirm = confirmState{
		title:      title,
		detail:     detail,
		confirmKey: confirmKey,
		run:        run,
	}
	m.modal = modalConfirm
}

func (m *Model) handleConfirmModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := msg.String()
	switch {
	case s == "y" || s == "Y" || msg.Type == tea.KeyEnter || (m.confirm.confirmKey != "" && s == m.confirm.confirmKey):
		run := m.confirm.run
		m.confirm = confirmState{}
		m.closeModal(modalConfirm)
		if run != nil {
			return m, run()
		}
		return m, nil
	case s == "n" || s == "N" || s == "q" || msg.Type == tea.KeyEsc:
		m.confirm = confirmState{}
		m.closeModal(modalConfirm)
		return m, nil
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
	m.closeModal(modalImageViewer)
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
	return m.modal != modalNone
}

func (m *Model) closeModal(k modalKind) {
	if m.modal == k {
		m.modal = modalNone
	}
}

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

func (m *Model) discardAllCmd() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		n, err := c.DiscardAllPending(ctx)
		return actionDoneMsg{toast: fmt.Sprintf("Discarded %d pending requests", n), err: err, refresh: true}
	}
}

func (m *Model) clearHistoryCmd() tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		n, err := c.ClearHistory(ctx)
		return actionDoneMsg{toast: fmt.Sprintf("Cleared %d finished requests", n), err: err, refresh: true}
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
