package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/markmelix/kosm/internal/api"
)

type dashboardReleaseView struct {
	name     string
	service  api.Service
	selected int
	loading  bool
	confirm  bool
	applying bool
	message  string
}

type dashboardHistory struct {
	name    string
	service api.Service
	err     error
}

type dashboardRollback struct {
	name    string
	service api.Service
	err     error
}

func (view *dashboardReleaseView) key(
	key string,
	load func(string) tea.Cmd,
	rollback func(string, api.RollbackRequest) tea.Cmd,
) tea.Cmd {
	if view.applying {
		return nil
	}

	if view.confirm {
		return view.confirmRollback(key, rollback)
	}

	switch key {
	case escapeKey:
		*view = dashboardReleaseView{}
	case "r":
		view.loading = true

		return load(view.name)
	case "up", "k":
		view.selected = max(0, view.selected-1)
	case "down", "j":
		view.selected = min(view.selected+1, max(0, len(view.service.Status.History)-1))
	case "enter":
		view.selectRollback()
	}

	return nil
}

func (view *dashboardReleaseView) selectRollback() {
	history := view.service.Status.History
	if view.loading || len(history) == 0 {
		return
	}

	record := history[view.selected]
	if record.Phase != "Ready" || record.ID == view.service.Metadata.Generation {
		view.message = "Select a previous successful release."

		return
	}

	view.confirm = true
}

func (view *dashboardReleaseView) confirmRollback(
	key string, rollback func(string, api.RollbackRequest) tea.Cmd,
) tea.Cmd {
	switch key {
	case escapeKey, "n":
		view.confirm = false
	case "y":
		view.confirm, view.applying = false, true
		view.message = "Requesting rollback…"

		options := api.RollbackRequest{
			ReleaseID: view.service.Status.History[view.selected].ID,
			Commit:    "", ResourceVersion: view.service.Metadata.ResourceVersion,
		}

		return rollback(view.name, options)
	}

	return nil
}

func (view *dashboardReleaseView) view(width, height int) string {
	const footerRows = 7

	rows := []string{"Releases for " + view.name}
	if view.loading {
		rows = append(rows, "Loading releases…")
	} else {
		rows = append(rows, view.releaseRows(max(1, height-footerRows))...)
	}

	if !view.loading && len(view.service.Status.History) > 0 {
		selected := view.service.Status.History[view.selected]
		rows = append(rows, selected.Spec.Source.Repository+"@"+selected.Spec.Source.Commit)
		if selected.Spec.Actor != "" {
			rows = append(rows, "Deployed by: "+releaseSubject(selected.Spec.Actor))
		}
	}

	if view.message != "" {
		rows = append(rows, view.message)
	}

	help := "↑/↓ Select  Enter Roll back  r Refresh  Esc Back"
	if view.confirm {
		selected := view.service.Status.History[view.selected]
		help = fmt.Sprintf(
			"Roll back to %s (#%d)?  y Confirm  n Cancel",
			shortCommit(selected),
			selected.ID,
		)
	}

	rows = append(rows, help)
	for index := range rows {
		rows[index] = dashboardText(rows[index], width)
	}

	return strings.Join(rows, "\n")
}

func (view *dashboardReleaseView) releaseRows(visible int) []string {
	history := view.service.Status.History
	if len(history) == 0 {
		return []string{"No recorded Git releases."}
	}

	start := max(0, view.selected-visible+1)
	end := min(len(history), start+visible)
	rows := make([]string, 0, end-start)
	for index := start; index < end; index++ {
		record := history[index]
		pointer, current := " ", ""
		if index == view.selected {
			pointer = ">"
		}

		if record.ID == view.service.Metadata.Generation {
			current = " (current)"
		}

		rows = append(rows, fmt.Sprintf(
			"%s #%d  %s  %-6s  %s%s  %s",
			pointer,
			record.ID,
			shortCommit(record),
			record.Phase,
			record.At,
			current,
			record.Spec.Image,
		))
	}

	return rows
}

func shortCommit(record api.ReleaseRecord) string {
	const width = 12

	commit := record.Spec.Source.Commit

	return commit[:min(width, len(commit))]
}

func (view *dashboardReleaseView) receiveHistory(message dashboardHistory) {
	if message.name != view.name || view.applying {
		return
	}

	view.loading = false
	if message.err != nil {
		view.message = message.err.Error()

		return
	}

	view.service, view.message = message.service, ""
	view.selected = min(view.selected, max(0, len(view.service.Status.History)-1))
}

func (view *dashboardReleaseView) receiveRollback(message dashboardRollback) {
	if message.name != view.name {
		return
	}

	view.applying = false
	if message.err != nil {
		view.message = message.err.Error()

		return
	}

	view.service = message.service
	view.message = fmt.Sprintf(
		"Rollback accepted. Rollout status: %s. Press r to refresh.",
		message.service.Phase(),
	)
}

func loadDashboardHistory(ctx context.Context, remote remoteClient, name string) tea.Cmd {
	return func() tea.Msg {
		request, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
		defer cancel()

		var service api.Service
		err := remote.json(request, http.MethodGet, api.ServicesPath+"/"+name, nil, &service)

		return dashboardHistory{name: name, service: service, err: err}
	}
}

func submitDashboardRollback(
	ctx context.Context,
	remote remoteClient,
	name string,
	options api.RollbackRequest,
) tea.Cmd {
	return func() tea.Msg {
		service, err := requestRollback(ctx, remote, name, options)

		return dashboardRollback{name: name, service: service, err: err}
	}
}
