package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var errSelectionCancelled = errors.New("selection cancelled")

type selectableArchiveFile struct {
	Entry FileIndexEntry
	Label string
}

type decryptSelectorModel struct {
	items      []selectableArchiveFile
	filtered   []int
	selected   map[int]bool
	cursor     int
	offset     int
	width      int
	height     int
	filter     textinput.Model
	filtering  bool
	cancelled  bool
	statusText string
}

var (
	selectorTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	selectorMutedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	selectorHelpStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	selectorActiveLine = lipgloss.NewStyle().Foreground(lipgloss.Color("229")).Background(lipgloss.Color("62"))
)

func SelectFilesToDecrypt(files []FileIndexEntry) ([]FileIndexEntry, error) {
	items := make([]selectableArchiveFile, 0, len(files))
	for _, file := range files {
		items = append(items, selectableArchiveFile{
			Entry: file,
			Label: fmt.Sprintf("%s (%s)", file.RelativePath, formatFileSize(file.OriginalSize)),
		})
	}

	program := tea.NewProgram(newDecryptSelectorModel(items), tea.WithAltScreen())
	result, err := program.Run()
	if err != nil {
		return nil, err
	}

	model, ok := result.(*decryptSelectorModel)
	if !ok {
		return nil, errors.New("unexpected selector result")
	}
	if model.cancelled {
		return nil, errSelectionCancelled
	}

	return model.selectedEntries(), nil
}

func newDecryptSelectorModel(items []selectableArchiveFile) *decryptSelectorModel {
	filter := textinput.New()
	filter.Placeholder = "Type to filter files"
	filter.Prompt = "Filter: "
	filter.CharLimit = 256
	filter.Width = 40

	model := &decryptSelectorModel{
		items:    items,
		filtered: make([]int, len(items)),
		selected: make(map[int]bool),
		width:    100,
		height:   24,
		filter:   filter,
	}
	for i := range items {
		model.filtered[i] = i
	}
	model.updateStatus()
	return model
}

func (m *decryptSelectorModel) Init() tea.Cmd {
	return textinput.Blink
}

func (m *decryptSelectorModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ensureCursorVisible()
		return m, nil
	case tea.KeyMsg:
		if m.filtering {
			switch msg.String() {
			case "esc", "tab":
				m.filtering = false
				m.filter.Blur()
				m.updateStatus()
				return m, nil
			}
		}

		switch msg.String() {
		case "ctrl+c", "q":
			m.cancelled = true
			return m, tea.Quit
		case "esc":
			if m.filtering {
				m.filtering = false
				m.filter.Blur()
				m.updateStatus()
				return m, nil
			}
			m.cancelled = true
			return m, tea.Quit
		case "/", "f":
			m.filtering = true
			m.filter.Focus()
			m.updateStatus()
			return m, nil
		case "up", "k":
			m.moveCursor(-1)
			return m, nil
		case "down", "j":
			m.moveCursor(1)
			return m, nil
		case "pgup", "b":
			m.moveCursor(-m.visibleItemCount())
			return m, nil
		case "pgdown":
			m.moveCursor(m.visibleItemCount())
			return m, nil
		case "home", "g":
			m.cursor = 0
			m.ensureCursorVisible()
			return m, nil
		case "end", "G":
			if len(m.filtered) > 0 {
				m.cursor = len(m.filtered) - 1
				m.ensureCursorVisible()
			}
			return m, nil
		case " ":
			m.toggleCurrentSelection()
			return m, nil
		case "ctrl+a":
			m.selectFiltered()
			return m, nil
		case "ctrl+u":
			m.clearSelection()
			return m, nil
		case "ctrl+l":
			m.filter.SetValue("")
			m.applyFilter()
			return m, nil
		case "enter":
			if len(m.selected) == 0 {
				m.statusText = "Select at least one file or press q to cancel."
				return m, nil
			}
			return m, tea.Quit
		}

		if m.filtering {
			previous := m.filter.Value()
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			if m.filter.Value() != previous {
				m.applyFilter()
			}
			return m, cmd
		}
	}

	return m, nil
}

func (m *decryptSelectorModel) View() string {
	title := selectorTitleStyle.Render("Select Files To Decrypt")
	summary := selectorMutedStyle.Render(fmt.Sprintf("%d total  %d visible  %d selected", len(m.items), len(m.filtered), len(m.selected)))

	filter := m.filter.View()
	if !m.filtering {
		filter = selectorMutedStyle.Render(filter + "  (/ to edit)")
	}

	body := m.renderVisibleItems()
	status := selectorMutedStyle.Render(m.statusText)
	help := selectorHelpStyle.Render("Arrows/jk move  space toggle  / filter  ctrl+a select visible  ctrl+u clear  enter decrypt  q cancel")

	return lipgloss.JoinVertical(lipgloss.Left, title, summary, filter, body, status, help)
}

func (m *decryptSelectorModel) renderVisibleItems() string {
	if len(m.filtered) == 0 {
		return selectorMutedStyle.Render("No files match the current filter.")
	}

	visibleCount := m.visibleItemCount()
	start := m.offset
	end := start + visibleCount
	if end > len(m.filtered) {
		end = len(m.filtered)
	}

	lines := make([]string, 0, end-start)
	lineWidth := maxInt(20, m.width-4)
	for visibleIndex := start; visibleIndex < end; visibleIndex++ {
		itemIndex := m.filtered[visibleIndex]
		item := m.items[itemIndex]

		cursor := " "
		if visibleIndex == m.cursor {
			cursor = ">"
		}

		checkbox := "[ ]"
		if m.selected[itemIndex] {
			checkbox = "[x]"
		}

		line := fmt.Sprintf("%s %s %s", cursor, checkbox, truncateForWidth(item.Label, lineWidth))
		if visibleIndex == m.cursor {
			line = selectorActiveLine.Width(lineWidth + 8).Render(line)
		}
		lines = append(lines, line)
	}

	return strings.Join(lines, "\n")
}

func (m *decryptSelectorModel) selectedEntries() []FileIndexEntry {
	selected := make([]FileIndexEntry, 0, len(m.selected))
	for index, item := range m.items {
		if m.selected[index] {
			selected = append(selected, item.Entry)
		}
	}
	return selected
}

func (m *decryptSelectorModel) moveCursor(delta int) {
	if len(m.filtered) == 0 {
		m.cursor = 0
		m.offset = 0
		m.updateStatus()
		return
	}

	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.filtered) {
		m.cursor = len(m.filtered) - 1
	}

	m.ensureCursorVisible()
}

func (m *decryptSelectorModel) ensureCursorVisible() {
	if len(m.filtered) == 0 {
		m.cursor = 0
		m.offset = 0
		m.updateStatus()
		return
	}

	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.filtered) {
		m.cursor = len(m.filtered) - 1
	}

	visibleCount := m.visibleItemCount()
	if visibleCount <= 0 {
		visibleCount = 1
	}

	maxOffset := len(m.filtered) - visibleCount
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
	if m.offset < 0 {
		m.offset = 0
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+visibleCount {
		m.offset = m.cursor - visibleCount + 1
	}
	if m.offset > maxOffset {
		m.offset = maxOffset
	}

	m.updateStatus()
}

func (m *decryptSelectorModel) visibleItemCount() int {
	visibleCount := m.height - 7
	if visibleCount < 5 {
		return 5
	}
	return visibleCount
}

func (m *decryptSelectorModel) toggleCurrentSelection() {
	if len(m.filtered) == 0 {
		m.statusText = "No files available to toggle."
		return
	}

	currentIndex := m.filtered[m.cursor]
	if m.selected[currentIndex] {
		delete(m.selected, currentIndex)
	} else {
		m.selected[currentIndex] = true
	}
	m.updateStatus()
}

func (m *decryptSelectorModel) selectFiltered() {
	for _, index := range m.filtered {
		m.selected[index] = true
	}
	m.updateStatus()
}

func (m *decryptSelectorModel) clearSelection() {
	m.selected = make(map[int]bool)
	m.updateStatus()
}

func (m *decryptSelectorModel) applyFilter() {
	query := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	m.filtered = m.filtered[:0]

	for index, item := range m.items {
		if query == "" {
			m.filtered = append(m.filtered, index)
			continue
		}

		if strings.Contains(strings.ToLower(item.Entry.RelativePath), query) || strings.Contains(strings.ToLower(item.Label), query) {
			m.filtered = append(m.filtered, index)
		}
	}

	m.cursor = 0
	m.offset = 0
	m.ensureCursorVisible()
}

func (m *decryptSelectorModel) updateStatus() {
	if m.filtering {
		m.statusText = "Filtering enabled. Press Esc or Tab to leave filter mode."
		return
	}

	if len(m.filtered) == 0 {
		m.statusText = "No files match the current filter."
		return
	}

	currentPath := m.items[m.filtered[m.cursor]].Entry.RelativePath
	m.statusText = fmt.Sprintf("Current: %s", currentPath)
}

func truncateForWidth(value string, maxWidth int) string {
	if maxWidth <= 3 {
		return value
	}

	runes := []rune(value)
	if len(runes) <= maxWidth {
		return value
	}

	return string(runes[:maxWidth-3]) + "..."
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
