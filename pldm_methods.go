package main

import (
	"fmt"

	"github.com/awesome-gocui/gocui"
	"github.com/manojkiraneda/lazydebugger/v2/parsers/pldm"
)

// A file opened before entering PLDM mode may contain only its tail in memory.
// Reload it once on mode entry so semantic searches include the entire capture.
func (app *App) reloadOfflinePLDMFile() bool {
	if app.sshMode || app.lastWindow != "varLogs" || app.lastSelected == "" {
		return false
	}
	app.filteredLogLines = nil // Invalidate the viewport's unchanged-filter cache.
	app.loadFileLogs(app.lastSelected, true)
	if app.testMode {
		app.applyFilter(true)
	}
	return true
}

// closestLineIndex returns the occurrence of line nearest the previous
// selection. PLDM requests can repeat byte-for-byte, so always choosing the
// first matching line could still make the viewport jump on refresh.
func closestLineIndex(lines []string, line string, previous int) int {
	bestIndex := -1
	bestDistance := len(lines) + 1
	for i, candidate := range lines {
		if candidate != line {
			continue
		}
		distance := i - previous
		if distance < 0 {
			distance = -distance
		}
		if distance < bestDistance {
			bestIndex = i
			bestDistance = distance
		}
	}
	return bestIndex
}

// Handle Space key in pldm_verbose mode: jump to the correlated request/response.
// The parser panel auto-updates via updatePldmPanel after the jump.
func (app *App) handlePldmParse(g *gocui.Gui, v *gocui.View) error {
	if app.selectFilterMode != "pldm_verbose" {
		app.showInterfaceInfo(g, false, "PLDM parser only works in pldm_verbose mode")
		return nil
	}

	if len(app.filteredLogLines) == 0 {
		app.showInterfaceInfo(g, true, "No log lines available")
		return nil
	}

	currentLineIndex := app.logScrollPos + app.selectedLogLine

	if currentLineIndex < 0 || currentLineIndex >= len(app.filteredLogLines) {
		app.showInterfaceInfo(g, true, fmt.Sprintf("Line index out of bounds: %d (total: %d)", currentLineIndex, len(app.filteredLogLines)))
		return nil
	}

	corrIdx := pldm.FindCorrelatedLine(app.filteredLogLines, currentLineIndex)
	if corrIdx < 0 {
		app.showInterfaceInfo(g, false, "No correlated message found within 5s window")
		return nil
	}

	// Jump selection to the correlated line and refresh both views.
	app.logScrollPos = corrIdx
	app.selectedLogLine = 0
	app.autoScroll = false
	if !app.testMode {
		app.updateStatus()
	}
	app.updateLogsView(false)
	app.updatePldmPanel(g)
	return nil
}

// Move selection up in PLDM mode
func (app *App) movePldmSelectionUp(g *gocui.Gui, v *gocui.View) error {
	if app.selectFilterMode != "pldm_verbose" {
		return app.scrollUpLogs(1)
	}

	// selectedLogLine is always 0 in PLDM mode; the selected line is logScrollPos.
	if app.logScrollPos > 0 {
		app.logScrollPos--
		app.autoScroll = false
		if !app.testMode {
			app.updateStatus()
		}
		app.updateLogsView(false)
		app.updatePldmPanel(g)
	}

	return nil
}

// Move selection down in PLDM mode
func (app *App) movePldmSelectionDown(g *gocui.Gui, v *gocui.View) error {
	if app.selectFilterMode != "pldm_verbose" {
		return app.scrollDownLogs(1)
	}

	// selectedLogLine is always 0 in PLDM mode; the selected line is logScrollPos.
	if app.logScrollPos < len(app.filteredLogLines)-1 {
		app.logScrollPos++
		if !app.testMode {
			app.updateStatus()
		}
		app.updateLogsView(false)
		app.updatePldmPanel(g)
	}

	return nil
}

// Scroll the PLDM parser panel up by step lines
func (app *App) scrollPldmPanelUp(g *gocui.Gui, step int) error {
	v, err := g.View("docker")
	if err != nil {
		return nil
	}
	if app.pldmTextSelection.active {
		app.movePldmTextSelection(v, -step)
		return nil
	}
	_, oy := v.Origin()
	newOy := oy - step
	if newOy < 0 {
		newOy = 0
	}
	v.SetOrigin(0, newOy) //nolint:errcheck
	return nil
}

// Scroll the PLDM parser panel down by step lines
func (app *App) scrollPldmPanelDown(g *gocui.Gui, step int) error {
	v, err := g.View("docker")
	if err != nil {
		return nil
	}
	if app.pldmTextSelection.active {
		app.movePldmTextSelection(v, step)
		return nil
	}
	_, oy := v.Origin()
	newOy := min(oy+step, max(0, v.LinesHeight()-1))
	v.SetOrigin(0, newOy) //nolint:errcheck
	return nil
}

// Update docker panel with current line's PLDM data
func (app *App) updatePldmPanel(g *gocui.Gui) {
	if app.selectFilterMode != "pldm_verbose" {
		return
	}
	// Keep selected text stable while incoming logs refresh in the background.
	if app.pldmTextSelection.active {
		return
	}
	defer func() {
		if v, err := g.View("docker"); err == nil {
			v.Subtitle = " v: select | y: copy | Y: copy all | Esc: clear "
			v.Highlight = false
			v.Autoscroll = false
		}
	}()

	if len(app.filteredLogLines) == 0 {
		return
	}

	currentLineIndex := app.logScrollPos + app.selectedLogLine
	if currentLineIndex < 0 || currentLineIndex >= len(app.filteredLogLines) {
		return
	}

	currentLine := app.filteredLogLines[currentLineIndex]
	hexBytes := pldm.ExtractHexBytes(currentLine)

	dockerView, err := g.View("docker")
	if err != nil {
		return
	}

	sensorID, hasSensorID := pldm.GetStateSensorPDRSensorID(app.filteredLogLines, currentLineIndex)
	if !hasSensorID {
		// A search can leave the response visible while excluding its request.
		// Resolve the selected rendered line back to the unfiltered journal and
		// correlate there, where the request's SensorID is still available.
		rawSelectedLine := ansiEscape.ReplaceAllString(currentLine, "")
		if rawIndex := closestLineIndex(app.currentLogLines, rawSelectedLine, currentLineIndex); rawIndex >= 0 {
			sensorID, hasSensorID = pldm.GetStateSensorPDRSensorID(app.currentLogLines, rawIndex)
		}
	}
	if hasSensorID {
		pldm.ParseAndDisplayWithStateSensorPDR(dockerView, hexBytes, sensorID, app.selectedFrameColor, app.selectedTitleColor, currentLine)
		return
	}
	pldm.ParseAndDisplay(dockerView, hexBytes, app.selectedFrameColor, app.selectedTitleColor, currentLine)
	// ReadFileByType responses contain no FileType. Resolve it from the matching
	// request, including the unfiltered journal when a search hides the request.
	if !pldm.IsReadFileByTypeResponse(currentLine) {
		return
	}
	fileType, found := pldm.GetReadFileByTypeFileType(app.filteredLogLines, currentLineIndex)
	if !found {
		rawSelectedLine := ansiEscape.ReplaceAllString(currentLine, "")
		if rawIndex := closestLineIndex(app.currentLogLines, rawSelectedLine, currentLineIndex); rawIndex >= 0 {
			fileType, found = pldm.GetReadFileByTypeFileType(app.currentLogLines, rawIndex)
		}
	}
	if !found {
		fmt.Fprintln(dockerView, "  FileType: unavailable (matching request not in loaded logs)")
		return
	}
	if name, ok := pldm.LookupFileTypeName(fileType); ok {
		fmt.Fprintf(dockerView, "  FileType (from request): 0x%04X (%s)\n", fileType, name)
	} else {
		fmt.Fprintf(dockerView, "  FileType (from request): 0x%04X\n", fileType)
	}
}
