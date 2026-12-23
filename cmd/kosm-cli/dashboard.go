package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/markmelix/kosm/internal/api"
)

const (
	dashboardRefreshInterval = 5 * time.Second
	escapeKey                = "esc"
)

var (
	errDashboardTerminal = errors.New("kosm dash requires an interactive terminal")
	errDashboardURL      = errors.New("service URL is invalid")
)

type dashboard struct {
	loadHistory  func(string) tea.Cmd
	rollback     func(string, api.RollbackRequest) tea.Cmd
	release      dashboardReleaseView
	fetch        tea.Cmd
	open         func(string) tea.Cmd
	services     []api.ServiceSummary
	selectedName string
	selected     int
	width        int
	height       int
	loaded       bool
	loadErr      error
	browserErr   error
}

type dashboardServices struct {
	services []api.ServiceSummary
	err      error
}

type dashboardRefresh struct{}

type dashboardBrowser struct{ err error }

func runDashboard(ctx context.Context, remote remoteClient) error {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return errDashboardTerminal
	}

	var model dashboard
	model.loadHistory = func(name string) tea.Cmd { return loadDashboardHistory(ctx, remote, name) }
	model.rollback = func(name string, options api.RollbackRequest) tea.Cmd {
		return submitDashboardRollback(ctx, remote, name, options)
	}
	model.fetch = func() tea.Msg { return fetchDashboardServices(ctx, remote) }
	model.open = func(address string) tea.Cmd {
		return func() tea.Msg { return openDashboardURL(ctx, address) }
	}

	config, err := readManifest()
	if err == nil {
		model.selectedName = config.Service.Name
	}

	program := tea.NewProgram(&model, tea.WithContext(ctx), tea.WithAltScreen())
	_, err = program.Run()
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("run dashboard: %w", err)
	}

	return nil
}

func (d *dashboard) Init() tea.Cmd {
	return d.fetch
}

//nolint:ireturn // Required by tea.Model.
func (d *dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch message := msg.(type) {
	case tea.WindowSizeMsg:
		d.width, d.height = message.Width, message.Height
	case dashboardServices:
		d.setServices(message)

		return d, tea.Tick(
			dashboardRefreshInterval,
			func(time.Time) tea.Msg { return dashboardRefresh{} },
		)
	case dashboardRefresh:
		return d, d.fetch
	case dashboardHistory:
		d.release.receiveHistory(message)
	case dashboardRollback:
		d.release.receiveRollback(message)
	case dashboardBrowser:
		d.browserErr = message.err
	case tea.KeyMsg:
		if d.release.name != "" && message.String() != "ctrl+c" && message.String() != "q" {
			return d, d.release.key(message.String(), d.loadHistory, d.rollback)
		}

		return d, d.key(message)
	}

	return d, nil
}

func (d *dashboard) View() string {
	const reservedRows = 4

	if d.width < 1 || d.height < reservedRows+1 {
		return ""
	}

	if d.release.name != "" {
		return d.release.view(d.width, d.height)
	}

	rows := d.serviceRows(d.height - reservedRows)
	lines := append([]string{"Kosm services"}, rows...)
	if d.browserErr != nil {
		lines = append(lines, d.browserErr.Error())
	}

	lines = append(lines, "↑/↓ Select  Enter Open  h Releases  q Quit")
	for index, line := range lines {
		lines[index] = dashboardText(line, d.width)
	}

	return strings.Join(lines, "\n")
}

func (d *dashboard) setServices(result dashboardServices) {
	d.loaded = true
	d.loadErr = result.err
	d.services = nil
	if result.err != nil {
		return
	}

	d.services = result.services
	d.selected = min(d.selected, max(0, len(d.services)-1))

	previous := slices.IndexFunc(d.services, func(service api.ServiceSummary) bool {
		return service.Name == d.selectedName
	})
	if previous >= 0 {
		d.selected = previous
	}
}

func (d *dashboard) key(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "q", escapeKey, "ctrl+c":
		return tea.Quit
	case "up", "k":
		d.selectRow(d.selected - 1)
	case "down", "j":
		d.selectRow(d.selected + 1)
	case "h":
		if len(d.services) > 0 {
			d.release = dashboardReleaseView{
				name: d.services[d.selected].Name, loading: true,
				service: api.Service{}, selected: 0, confirm: false, applying: false, message: "",
			}

			return d.loadHistory(d.release.name)
		}
	case "enter":
		if len(d.services) > 0 {
			return d.openSelected()
		}
	}

	return nil
}

func (d *dashboard) selectRow(index int) {
	if len(d.services) == 0 {
		return
	}

	d.selected = min(max(0, index), len(d.services)-1)
	d.selectedName = d.services[d.selected].Name
	d.browserErr = nil
}

func (d *dashboard) openSelected() tea.Cmd {
	address := d.services[d.selected].URL
	if address == "" {
		d.browserErr = errURLPending

		return nil
	}

	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		(parsed.Scheme != "http" && parsed.Scheme != httpsScheme) {
		d.browserErr = errDashboardURL

		return nil
	}

	d.browserErr = nil

	return d.open(address)
}

func (d *dashboard) serviceRows(visible int) []string {
	switch {
	case d.loadErr != nil:
		return []string{d.loadErr.Error()}
	case !d.loaded:
		return []string{"Loading services…"}
	case len(d.services) == 0:
		return []string{"No services deployed."}
	}

	const (
		columnWidthDivisor = 4
		maxNameWidth       = 40
		maxPhaseWidth      = 14
	)

	nameWidth := min(maxNameWidth, max(len("Service"), d.width/columnWidthDivisor))
	phaseWidth := min(maxPhaseWidth, max(len("Status"), d.width/columnWidthDivisor))
	rows := []string{
		fmt.Sprintf("  %-*s  %-*s  %s", nameWidth, "Service", phaseWidth, "Status", "URL"),
	}

	start := max(0, d.selected-visible+1)
	end := min(len(d.services), start+visible)
	for index := start; index < end; index++ {
		pointer := " "
		if index == d.selected {
			pointer = ">"
		}

		service := d.services[index]
		rows = append(rows, fmt.Sprintf(
			"%s %-*s  %-*s  %s", pointer, nameWidth, dashboardText(service.Name, nameWidth),
			phaseWidth, dashboardText(service.Phase, phaseWidth), service.URL,
		))
	}

	return rows
}

func dashboardText(value string, width int) string {
	singleLine := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}

		return r
	}, ansi.Strip(value))

	return ansi.Truncate(singleLine, width, "…")
}

func fetchDashboardServices(ctx context.Context, remote remoteClient) dashboardServices {
	request, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	var services []api.ServiceSummary
	err := remote.json(request, http.MethodGet, api.ServicesPath, nil, &services)

	return dashboardServices{services: services, err: err}
}

func openDashboardURL(ctx context.Context, address string) dashboardBrowser {
	request, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	command := browserCommand(request)
	command.Args = append(command.Args, address)
	err := command.Run()

	return dashboardBrowser{err: err}
}
