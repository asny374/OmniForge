package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/checkpoint"
)

func TestReq08StructuredSchemeRunCommandsAndLegacyCheckpointGate(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "OmniForge_Data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)
	yamlStr := `schema_version: 1
meta:
  name: req08-test
  version: "1.0"
  source: imported
pipeline:
  - step: for_each_partition
    filter: [system]
    steps:
      - step: run_command
        params:
          cmd: echo
          args: ["${partition}", "${output_dir}"]
          workdir: "${output_dir}"
`
	insp := svc.InspectSchemeRunCommandsDetailed("", yamlStr)
	if !insp.OK {
		t.Fatalf("InspectSchemeRunCommandsDetailed failed: %+v", insp.Error)
	}
	if insp.Data.Source != "imported" || insp.Data.SchemeHash == "" || len(insp.Data.Commands) != 1 {
		t.Fatalf("unexpected inspection result: %+v", insp.Data)
	}
	cmd := insp.Data.Commands[0]
	if !strings.Contains(cmd.ExpandedExample, "system") || len(cmd.VarsUsed) != 2 || cmd.Hash == "" {
		t.Fatalf("expected expanded example + 2 vars + hash, got %+v", cmd)
	}

	// Legacy checkpoint with confirmRunCommand=true but NO approvedCommandHashes -> must be blocked on ResumeTask!
	cpID := "cp-req08-legacy"
	outDir := filepath.Join(t.TempDir(), "out")
	_ = os.MkdirAll(outDir, 0o755)
	legacyCP := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            cpID,
		Kind:          checkpoint.KindSchemeRun,
		Title:         "legacy-scheme",
		OutputDir:     outDir,
		Status:        checkpoint.StatusInterrupted,
		Params: map[string]any{
			"rawYaml":           yamlStr,
			"confirmRunCommand": true, // legacy flag WITHOUT approvedCommandHashes!
		},
	}
	if err := svc.checkpoints.Save(legacyCP); err != nil {
		t.Fatalf("save legacy checkpoint: %v", err)
	}
	res := svc.ResumeTaskCheckpoint(cpID)
	if res.OK {
		t.Fatalf("expected legacy checkpoint without approvedCommandHashes to be blocked on resume")
	}
}

func TestReq11ExpandedPrivacyRedactionAndPreviewCounts(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "OmniForge_Data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)
	sensitive := strings.Join([]string{
		"ro.serialno=ABCD12345678",
		"ro.boot.serialno=ZYX987654321",
		"imei=861234567890123",
		"meid=A10000492B1C2D",
		"client=192.168.1.42 ipv6=2001:db8:85a3:0:0:8a2e:370:7334",
		"wifi.ssid=MyHomeWiFi_5G",
		"user=tester.private@example.com",
		"token=ghp_supersecret12345",
	}, " | ")

	redacted, counts := applog.RedactPrivacyData(sensitive)
	for _, leaked := range []string{
		"ABCD12345678",
		"ZYX987654321",
		"861234567890123",
		"A10000492B1C2D",
		"192.168.1.42",
		"2001:db8:85a3",
		"MyHomeWiFi_5G",
		"tester.private@example.com",
		"ghp_supersecret12345",
	} {
		if strings.Contains(redacted, leaked) {
			t.Fatalf("sensitive token %q leaked in redacted output:\n%s", leaked, redacted)
		}
	}
	if counts.Serials < 2 || counts.IMEIs < 2 || counts.IPs < 2 || counts.WiFiSSIDs < 1 || counts.Emails < 1 || counts.Credentials < 1 {
		t.Fatalf("unexpected redaction counts: %+v", counts)
	}

	// Verify DiagnosticBundlePreview and FeedbackPreview surface hit counts
	svc.logger.Info("req11", "device info", sensitive)
	diagPrev := svc.PreviewDiagnosticBundle(applog.Filter{Limit: 100})
	if !diagPrev.OK || diagPrev.Data.RedactionHits.Total == 0 {
		t.Fatalf("expected non-zero redaction hits in diagnostic preview: %+v", diagPrev)
	}
	fbPrev := svc.PreviewFeedbackBundle()
	if !fbPrev.OK || fbPrev.Data.RedactionHits.Total == 0 {
		t.Fatalf("expected non-zero redaction hits in feedback preview: %+v", fbPrev)
	}
}
