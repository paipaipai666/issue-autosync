package model_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const moduleFile = "IssueAutomation.tla"

const toolsJarURL = "https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar"

const toolsJarSHA256 = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	return abs
}

func toolsJar(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("TLA2TOOLS"); path != "" {
		return path
	}
	candidate := filepath.Join(repoRoot(t), ".cache", "tla2tools.jar")
	if _, err := os.Stat(candidate); err != nil {
		return ""
	}
	verifyJar(t, candidate)
	return candidate
}

func verifyJar(t *testing.T, path string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(content)
	got := hex.EncodeToString(sum[:])
	if got != toolsJarSHA256 {
		t.Fatalf("%s has sha256 %s, want %s; delete it and run `make model` to fetch %s",
			path, got, toolsJarSHA256, toolsJarURL)
	}
}

func runTLC(t *testing.T, jar, config string) (string, int) {
	t.Helper()
	return runTLCModule(t, jar, config, moduleFile)
}

func runTLCModule(t *testing.T, jar, config, module string) (string, int) {
	t.Helper()
	metaDir := t.TempDir()
	cmd := exec.Command("java", "-cp", jar, "tlc2.TLC", "-config", config, "-metadir", metaDir, "-cleanup", module)
	cmd.Dir = filepath.Join(repoRoot(t), "model")
	output, err := cmd.CombinedOutput()
	if err == nil {
		return string(output), 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("run TLC: %v", err)
	}
	return string(output), exit.ExitCode()
}

func requireTLC(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("java"); err != nil {
		t.Skip("java is not on PATH; install Java 11 or later to run the model checks")
	}
	jar := toolsJar(t)
	if jar == "" {
		t.Skip("tla2tools.jar not found; run `make model:fetch` or set TLA2TOOLS")
	}
	return jar
}

func TestModelHoldsForSingleHost(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLC(t, jar, "IssueAutomation.cfg")
	if code != 0 || strings.Contains(output, "Error:") {
		t.Fatalf("model check failed with exit %d:\n%s", code, output)
	}
	if !strings.Contains(output, "states generated") {
		t.Fatalf("TLC produced no state count, so the run proves nothing:\n%s", output)
	}
}

func TestModelFindsDoubleClaimAcrossHosts(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLC(t, jar, "MultiHost.cfg")
	if code == 0 {
		t.Fatalf("the model lost its teeth: two hosts shared a claim without a violation\n%s", output)
	}
	if !strings.Contains(output, "Invariant NoDoubleClaim is violated") {
		t.Fatalf("expected a NoDoubleClaim violation, got exit %d:\n%s", code, output)
	}
}

func TestModelShowsDroppedGateBreaksDone(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLC(t, jar, "NoGate.cfg")
	if code == 0 {
		t.Fatalf("a deployment without a gate still finished every issue, so the gate proves nothing\n%s", output)
	}
	if !strings.Contains(output, "Invariant DonePassedGate is violated") {
		t.Fatalf("expected a DonePassedGate violation, got exit %d:\n%s", code, output)
	}
}

func TestModelLeaseKeepsTwoHostsSafe(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLC(t, jar, "Leased.cfg")
	if code != 0 || strings.Contains(output, "Error:") {
		t.Fatalf("the lease did not make two hosts safe, exit %d:\n%s", code, output)
	}
	if !strings.Contains(output, "states generated") {
		t.Fatalf("TLC produced no state count, so the run proves nothing:\n%s", output)
	}
}
func TestModelRequiresAGateBeforeLanding(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLCModule(t, jar, "WorkflowControl.cfg", "WorkflowControl.tla")
	if code != 0 || strings.Contains(output, "Error:") {
		t.Fatalf("workflow control model failed with exit %d:\n%s", code, output)
	}
	if !strings.Contains(output, "states generated") {
		t.Fatalf("TLC produced no state count, so the run proves nothing:\n%s", output)
	}
}

func TestModelShowsLandingOnAStaleGate(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLCModule(t, jar, "WorkflowStaleGate.cfg", "WorkflowControl.tla")
	if code == 0 {
		t.Fatalf("dropping the fresh-gate check should fail the model:\n%s", output)
	}
	if !strings.Contains(output, "Invariant LandedNeedsFreshGate is violated") {
		t.Fatalf("unexpected counterexample:\n%s", output)
	}
}

func TestModelShowsLandingWithoutAGate(t *testing.T) {
	jar := requireTLC(t)
	output, code := runTLCModule(t, jar, "WorkflowNoGate.cfg", "WorkflowControl.tla")
	if code == 0 {
		t.Fatalf("dropping the gate check should fail the model:\n%s", output)
	}
	if !strings.Contains(output, "Invariant LandedNeedsGreenGate is violated") {
		t.Fatalf("unexpected counterexample:\n%s", output)
	}
}
