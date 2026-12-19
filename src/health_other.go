//go:build !windows

package main

import "strings"

func healthReport() string {
	it := hlItem{Title: "Uptime", Text: strings.TrimSpace(run("uptime"))}
	if it.Text == "" {
		it.Status = hlNoData
	}
	return hlRender([]hlItem{it, {hlNoData, "Other", "available on Windows only"}})
}
