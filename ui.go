package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/gum/v2/style"
	"charm.land/lipgloss/v2"
)

var (
	colorPink   = lipgloss.Color("212")
	colorGreen  = lipgloss.Color("42")
	colorYellow = lipgloss.Color("214")
	colorRed    = lipgloss.Color("196")
)

var (
	titleStyle   = lipgloss.NewStyle().Bold(true).Foreground(colorPink)
	faintStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	valueStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	percentStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252"))
	successStyle = lipgloss.NewStyle().Bold(true).Foreground(colorGreen)
	warnStyle    = lipgloss.NewStyle().Bold(true).Foreground(colorYellow)
	errorStyle   = lipgloss.NewStyle().Bold(true).Foreground(colorRed)
	resumeStyle  = lipgloss.NewStyle().Foreground(colorYellow)
)

type uiPhase int

const (
	phaseScanning uiPhase = iota
	phaseCopying
	phaseDone
)

type tickMsg time.Time

// uiModel is the Bubble Tea model for the progress screen. Its visual frame is
// rendered with gum's style package and its gradients come from Bubbles'
// progress component.
type uiModel struct {
	events <-chan event
	cancel context.CancelFunc

	width  int
	height int
	phase  uiPhase

	fileBar    progress.Model
	overallBar progress.Model
	spinner    spinner.Model

	totalBytes   int64
	totalFiles   int
	overallBytes int64
	runBytes     int64
	filesDone    int

	currentSrc     string
	currentSize    int64
	currentBytes   int64
	currentResume  int64
	currentIndex   int
	currentResumed bool

	errorsCount   int
	warningsCount int

	started      time.Time
	elapsed      time.Duration
	speed        float64
	lastTick     time.Time
	lastRunBytes int64

	cancelling bool
	result     doneEvent
}

func newUIModel(cancel context.CancelFunc, events <-chan event) uiModel {
	sp := spinner.New(
		spinner.WithSpinner(spinner.Dot),
		spinner.WithStyle(lipgloss.NewStyle().Foreground(colorPink)),
	)
	return uiModel{
		events:     events,
		cancel:     cancel,
		width:      80,
		height:     24,
		phase:      phaseScanning,
		fileBar:    newProgressBar(),
		overallBar: newProgressBar(),
		spinner:    sp,
		started:    time.Now(),
	}
}

func newProgressBar() progress.Model {
	p := progress.New(
		progress.WithDefaultBlend(),
		progress.WithoutPercentage(),
		progress.WithScaled(true),
		progress.WithWidth(40),
	)
	p.EmptyColor = lipgloss.Color("238")
	return p
}

func (m uiModel) Init() tea.Cmd {
	return tea.Batch(
		func() tea.Msg { return m.spinner.Tick() },
		tickCmd(),
		waitForEvent(m.events),
	)
}

func tickCmd() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func waitForEvent(ch <-chan event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return doneEvent{Cancelled: true}
		}
		return ev
	}
}

func quitSoon() tea.Cmd {
	return tea.Tick(60*time.Millisecond, func(time.Time) tea.Msg {
		return tea.Quit()
	})
}

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if m.phase == phaseDone {
				return m, tea.Quit
			}
			if !m.cancelling {
				m.cancelling = true
				m.cancel()
			}
		}
		return m, nil

	case spinner.TickMsg:
		if m.phase != phaseScanning {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tickMsg:
		if m.phase != phaseCopying {
			return m, nil
		}
		now := time.Now()
		m.elapsed = now.Sub(m.started)
		dt := now.Sub(m.lastTick).Seconds()
		if dt > 0 {
			instant := float64(m.runBytes-m.lastRunBytes) / dt
			if instant < 0 {
				instant = 0
			}
			if m.speed == 0 {
				m.speed = instant
			} else {
				m.speed = 0.75*m.speed + 0.25*instant
			}
		}
		m.lastTick = now
		m.lastRunBytes = m.runBytes
		return m, tickCmd()

	case planEvent:
		m.phase = phaseCopying
		m.totalBytes = msg.TotalBytes
		m.totalFiles = msg.TotalFiles
		m.started = time.Now()
		m.lastTick = m.started
		m.lastRunBytes = m.runBytes
		return m, tea.Batch(waitForEvent(m.events), tickCmd())

	case fileStartEvent:
		m.currentSrc = msg.Src
		m.currentSize = msg.Size
		m.currentBytes = msg.ResumeOffset
		m.currentResume = msg.ResumeOffset
		m.currentIndex = msg.FileIndex
		m.currentResumed = msg.ResumeOffset > 0
		m.overallBytes = msg.OverallBytes
		m.runBytes = msg.RunBytes
		return m, waitForEvent(m.events)

	case copyProgressEvent:
		m.currentBytes = msg.FileBytes
		m.overallBytes = msg.OverallBytes
		m.runBytes = msg.RunBytes
		return m, waitForEvent(m.events)

	case fileDoneEvent:
		m.filesDone++
		m.currentBytes = msg.FileBytes
		m.overallBytes = msg.OverallBytes
		m.runBytes = msg.RunBytes
		return m, waitForEvent(m.events)

	case errorEvent:
		m.errorsCount++
		return m, waitForEvent(m.events)

	case warningEvent:
		m.warningsCount++
		return m, waitForEvent(m.events)

	case verboseEvent:
		return m, waitForEvent(m.events)

	case doneEvent:
		m.phase = phaseDone
		m.result = msg
		m.overallBytes = msg.OverallBytes
		m.runBytes = msg.RunBytes
		m.elapsed = msg.Elapsed
		m.errorsCount = msg.Errors
		m.warningsCount = msg.Warnings
		if msg.FilesCopied > 0 {
			m.filesDone = msg.FilesCopied
		}
		return m, quitSoon()
	}
	return m, nil
}

func (m uiModel) View() tea.View {
	content := m.render()
	if m.phase == phaseDone {
		// Bubble Tea v2's inline renderer erases the final line of the view
		// when the program closes, which would cut off the box's bottom
		// border. Ending the finished view with a newline puts an empty line
		// at the bottom for Bubble Tea to erase instead.
		content += "\n"
	}
	return tea.NewView(content)
}

func (m uiModel) layout() (boxWidth, contentWidth int, bordered bool) {
	w := m.width
	if w <= 0 {
		w = 80
	}
	if w >= 48 {
		bw := w - 2
		if bw > 78 {
			bw = 78
		}
		return bw, bw - 6, true
	}
	cw := w - 1
	if cw < 10 {
		cw = 10
	}
	return w, cw, false
}

func (m uiModel) render() string {
	_, cw, _ := m.layout()
	borderColor := "212"
	var content string

	switch m.phase {
	case phaseScanning:
		content = m.scanningView(cw)
	case phaseCopying:
		content = m.copyingView(cw)
	case phaseDone:
		if m.result.Cancelled {
			borderColor = "214"
		} else if m.result.Errors > 0 {
			borderColor = "196"
		} else {
			borderColor = "42"
		}
		content = m.doneView(cw)
	}

	return m.renderBox(content, borderColor)
}

func (m uiModel) renderBox(content, borderColor string) string {
	bw, _, bordered := m.layout()
	if !bordered {
		return content
	}
	box := style.Styles{
		Border:           "rounded",
		BorderForeground: borderColor,
		Padding:          "1 2",
		Align:            "left",
		Margin:           "0 0",
		Width:            bw,
	}.ToLipgloss()
	return box.Render(content)
}

func (m uiModel) scanningView(cw int) string {
	header := titleStyle.Render("gumcp") + faintStyle.Render("  ·  scanning")
	body := m.spinner.View() + "  " + valueStyle.Render("Scanning source files…")
	hint := faintStyle.Render(truncateRight("ctrl+c to cancel", cw))
	return strings.Join([]string{header, "", body, "", hint}, "\n")
}

func (m uiModel) copyingView(cw int) string {
	headerLeft := titleStyle.Render("gumcp") + faintStyle.Render("  ·  copying")
	if m.cancelling {
		headerLeft = titleStyle.Render("gumcp") + faintStyle.Render("  ·  pausing")
	}
	headerRight := ""
	if m.totalFiles > 0 {
		idx := m.currentIndex
		if idx > m.totalFiles {
			idx = m.totalFiles
		}
		headerRight = faintStyle.Render(fmt.Sprintf("%d/%d files", idx, m.totalFiles))
	}

	lines := []string{
		joinLeftRight(headerLeft, headerRight, cw),
		"",
	}

	name := m.currentSrc
	if name == "" {
		name = "Preparing…"
	}
	lines = append(lines, valueStyle.Render(truncateLeft(name, cw)))

	currentPercent := 1.0
	if m.currentSize > 0 {
		currentPercent = clamp01(float64(m.currentBytes) / float64(m.currentSize))
	} else if m.currentSrc == "" {
		currentPercent = 0
	}
	lines = append(lines, renderBar(m.fileBar, currentPercent, cw))

	stats := fmt.Sprintf("%s / %s  ·  %s/s  ·  ETA %s",
		formatBytes(m.currentBytes),
		formatBytes(m.currentSize),
		formatSpeed(m.speed),
		formatETA(m.totalBytes-m.overallBytes, m.speed),
	)
	if m.speed <= 0 {
		stats = fmt.Sprintf("%s / %s  ·  —  ·  ETA —",
			formatBytes(m.currentBytes), formatBytes(m.currentSize))
	}
	lines = append(lines, valueStyle.Render(truncateRight(stats, cw)))

	if m.currentResumed && m.currentResume > 0 {
		lines = append(lines, resumeStyle.Render(truncateRight("↻ resumed from "+formatBytes(m.currentResume), cw)))
	}

	if m.totalFiles > 1 {
		lines = append(lines, "")
		label := faintStyle.Render("overall") + "  "
		overallPercent := 0.0
		if m.totalBytes > 0 {
			overallPercent = clamp01(float64(m.overallBytes) / float64(m.totalBytes))
		} else if m.totalFiles > 0 {
			overallPercent = clamp01(float64(m.filesDone) / float64(m.totalFiles))
		}
		lines = append(lines, label+renderBar(m.overallBar, overallPercent, cw-lipgloss.Width(label)))
	}

	lines = append(lines, "")
	hint := "ctrl+c to pause · rerun the same command to resume"
	if m.cancelling {
		hint = "pausing… progress will be saved for resume"
	}
	lines = append(lines, faintStyle.Render(truncateRight(hint, cw)))
	return strings.Join(lines, "\n")
}

func (m uiModel) doneView(cw int) string {
	elapsed := formatDuration(m.result.Elapsed)
	status := "done"
	if m.result.Cancelled {
		status = "paused"
	} else if m.result.Errors > 0 {
		status = "finished with errors"
	}
	header := titleStyle.Render("gumcp") + faintStyle.Render("  ·  "+status)
	lines := []string{header, ""}

	switch {
	case m.result.Cancelled:
		summary := fmt.Sprintf("⏸ Paused · %s ready · rerun the same command to resume", formatBytes(m.result.OverallBytes))
		lines = append(lines, warnStyle.Render(summary))
		lines = append(lines, faintStyle.Render("Interrupted copies are kept in place and will continue where they stopped."))
	case m.result.Errors > 0:
		summary := fmt.Sprintf("! %s · %s copied · %s in %s",
			plural(m.result.Errors, "error"),
			plural(m.result.FilesCopied, "file"),
			formatBytes(m.result.BytesCopied),
			elapsed,
		)
		lines = append(lines, errorStyle.Render(summary))
		lines = append(lines, faintStyle.Render("See the error messages printed below."))
	default:
		summary := fmt.Sprintf("✓ Copied %s · %s in %s",
			plural(m.result.FilesCopied, "file"),
			formatBytes(m.result.BytesCopied),
			elapsed,
		)
		lines = append(lines, successStyle.Render(summary))
		if m.result.ResumedBytes > 0 {
			lines = append(lines, resumeStyle.Render(fmt.Sprintf("↻ %s resumed from a previous run", formatBytes(m.result.ResumedBytes))))
		}
		if m.result.FilesCopied == 0 && m.result.Errors == 0 {
			lines = append(lines, faintStyle.Render("Nothing needed to be copied."))
		}
	}
	if m.result.Warnings > 0 {
		lines = append(lines, faintStyle.Render(fmt.Sprintf("%s recorded.", plural(m.result.Warnings, "warning"))))
	}
	return strings.Join(lines, "\n")
}

func renderBar(bar progress.Model, percent float64, totalWidth int) string {
	percent = clamp01(percent)
	percentText := fmt.Sprintf("%3.0f%%", percent*100)
	percentWidth := lipgloss.Width(percentText)
	barWidth := totalWidth - percentWidth - 1
	if barWidth < 8 {
		barWidth = 8
	}
	bar.SetWidth(barWidth)
	return bar.ViewAs(percent) + " " + percentStyle.Render(percentText)
}

func joinLeftRight(left, right string, width int) string {
	if right == "" {
		return left
	}
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func formatSpeed(speed float64) string {
	if speed <= 0 {
		return "0 B"
	}
	return formatBytes(int64(speed))
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
