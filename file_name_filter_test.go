package main

import (
	"compress/gzip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awesome-gocui/gocui"
	"github.com/manojkiraneda/lazydebugger/v2/parsers/pldm"
)

func TestFileNameInParserPanel(t *testing.T) {
	gui, err := gocui.NewGui(gocui.OutputSimulator, true)
	if err != nil {
		t.Fatal(err)
	}
	defer gui.Close()
	view, err := gui.SetView("docker", 0, 0, 100, 40, 0)
	if err != nil && err != gocui.ErrUnknownView {
		t.Fatal(err)
	}
	for _, command := range []byte{4, 5, 6, 7} {
		for _, tc := range []struct {
			handle byte
			name   string
		}{{0, "PHYP-NVRAM"}, {1, "PHYP-NVRAM-CKSUM"}, {2, "80d00048.lid"}} {
			payload := fmt.Sprintf("80 3F %02X %02X 00 00 00 00 00 00 00 01 00 00 00 00 00 00 00 00 00 00 00", command, tc.handle)
			if err := pldm.ParseAndDisplay(view, payload, 0, 0); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(view.Buffer(), "\n    FileName: "+tc.name+"\n") || strings.Contains(view.Buffer(), "/var/lib/") {
				t.Fatalf("command %02X handle %d missing leaf name:\n%s", command, tc.handle, view.Buffer())
			}
		}
	}
}

func TestVerboseFileNameFilter(t *testing.T) {
	app := &App{}
	for _, tc := range []struct {
		name, payload, filter string
		want                  bool
	}{
		{"read file", "80 3F 04 00 00 00 00", "NVRAM", true},
		{"write file", "80 3F 05 02 00 00 00", "80d00048.lid", true},
		{"read file wrong handle", "80 3F 04 01 00 00 00", "80d00048.lid", false},
		{"write file response", "00 3F 05 00 00 00 00", "NVRAM", false},
		{"nvram read", "80 3F 06 00 00 00 00", "NVRAM", true},
		{"mctp framed request", "08 01 80 3F 06 00 00 00 00", "NVRAM", true},
		{"nvram write", "80 3F 07 00 00 00 00", "phyp-nvram", true},
		{"checksum", "80 3F 06 01 00 00 00", "PHYP-NVRAM-CKSUM", true},
		{"checksum excludes nvram", "80 3F 06 00 00 00 00", "PHYP-NVRAM-CKSUM", false},
		{"lid", "80 3F 06 02 00 00 00", "80d00048.lid", true},
		{"alternate path", "80 3F 07 02 00 00 00", "/var/lib/phosphor-software-manager/hostfw/running/80d00048.lid", true},
		{"full width", "80 3F 06 00 01 00 00", "NVRAM", false},
		{"response has no handle", "00 3F 06 00 00 00 00", "NVRAM", false},
		{"by type excluded", "80 3F 08 00 00 00 00", "NVRAM", false},
		{"truncated", "80 3F 06 00 00", "NVRAM", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			direction := "Tx: "
			if tc.name == "mctp framed request" {
				direction = "Rx: "
			}
			got := app.pldmVerboseFilter("pldmd "+direction+tc.payload, tc.filter) != ""
			if got != tc.want {
				t.Fatalf("matched = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVerboseNVRAMWriteFromMemoryLogFormats(t *testing.T) {
	payload := "9d 3f 07 00 00 00 00 00 00 00 00 00 f0 08 00 00 40 01 00 00 00 00 00"
	app := &App{}
	for _, prefix := range []string{
		"Rx: ",
		"  Rx : ",
		"pldmd Rx: ",
		"Nov 25 12:39:16 host pldmd[123]: Rx: ",
		"Nov 25 06:40:44 rain11bmc-1 pldmd[1158]: Rx: ",
		"2026-11-25 UTC 12:39:16.894775728 : Rx: ",
	} {
		t.Run(prefix, func(t *testing.T) {
			line := prefix + payload
			for _, filter := range []string{"", "nvram", "NVRAM", "phyp-nvram"} {
				got := app.pldmVerboseFilter(line, filter)
				if got == "" {
					t.Fatalf("filter %q excluded the NVRAM write: %s", filter, line)
				}
				if extracted := strings.ToLower(pldm.ExtractHexBytes(got)); extracted != payload {
					t.Fatalf("filter changed the PLDM bytes: %q", extracted)
				}
			}
			if got := app.pldmVerboseFilter(line, "PHYP-NVRAM-CKSUM"); got != "" {
				t.Fatal("handle zero incorrectly matched checksum handle one")
			}
		})
	}
}

func TestOfflineNVRAMSearchIncludesRecordsBeforeFileTail(t *testing.T) {
	if _, err := exec.LookPath("tail"); err != nil {
		t.Skip("Unix offline reader requires tail")
	}
	line := "Nov 25 06:40:44 rain11bmc-1 pldmd[1158]: Rx: 9d 3f 07 00 00 00 00 00 00 00 00 00 f0 08 00 00 40 01 00 00 00 00 00"
	filename := filepath.Join(t.TempDir(), "recorder.log")
	content := line + "\n" + strings.Repeat("Nov 25 06:40:45 host pldmd[1158]: Rx: 80 02 51 00\n", 10000)
	if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	app := &App{testMode: true, getOS: "darwin", selectFilterMode: "default", logViewCount: "10000", logfiles: []Logfile{{name: "recorder", path: filename}}, lastWindow: "varLogs", lastSelected: "recorder"}
	app.loadFileLogs("recorder", true)
	if strings.Contains(strings.Join(app.currentLogLines, "\n"), line) {
		t.Fatal("ordinary file browsing should still use the tail limit")
	}
	app.selectFilterMode = "pldm_verbose"
	app.filterText = "nvram"
	if !app.reloadOfflinePLDMFile() {
		t.Fatal("entering PLDM mode did not reload the offline file")
	}
	if len(app.filteredLogLines) != 3 || removeANSI(app.filteredLogLines[0]) != line {
		t.Fatalf("full-file search did not reveal the NVRAM record: %q", app.filteredLogLines)
	}
	gui, err := gocui.NewGui(gocui.OutputSimulator, true)
	if err != nil {
		t.Fatal(err)
	}
	defer gui.Close()
	for _, name := range []string{"logs", "scrollLogs"} {
		x0, x1 := 0, 200
		if name == "scrollLogs" {
			x0, x1 = 201, 205
		}
		if _, err := gui.SetView(name, x0, 0, x1, 12, 0); err != nil && err != gocui.ErrUnknownView {
			t.Fatal(err)
		}
	}
	app.gui = gui
	app.updateLogsView(false)
	view, _ := gui.View("logs")
	if !strings.Contains(view.Buffer(), line) {
		t.Fatal("matched NVRAM record was not rendered in the log view")
	}
}

func TestOfflineCompressedPLDMSearchIncludesEntireCapture(t *testing.T) {
	if _, err := exec.LookPath("gzip"); err != nil {
		t.Skip("requires gzip")
	}
	if _, err := exec.LookPath("cat"); err != nil {
		t.Skip("requires cat")
	}
	line := "Nov 25 06:40:44 host pldmd: Rx: 9d 3f 07 00 00 00 00"
	filename := filepath.Join(t.TempDir(), "capture.log.gz")
	file, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	writer := gzip.NewWriter(file)
	if _, err := writer.Write([]byte(line + "\n" + strings.Repeat("unrelated log\n", 100))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	app := &App{testMode: true, getOS: "darwin", selectFilterMode: "pldm_verbose", filterText: "nvram", logViewCount: "2", logfiles: []Logfile{{name: "capture", path: filename}}}
	app.loadFileLogs("capture", true)
	app.applyFilter(false)
	if len(app.filteredLogLines) != 3 || removeANSI(app.filteredLogLines[0]) != line {
		t.Fatal("compressed file search lost the early NVRAM message")
	}
}

func TestWindowsPLDMReaderIncludesEntireCapture(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "capture.log")
	content := "early NVRAM message\n" + strings.Repeat("later log entry\n", 1000)
	if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	app := &App{selectFilterMode: "pldm_verbose", logViewCount: "2"}
	got, message := app.loadWinFileLog(filename)
	if message != "nil" || string(got) != content {
		t.Fatalf("full capture not read: %s", message)
	}
}
