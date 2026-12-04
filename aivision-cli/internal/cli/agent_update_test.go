//go:build !windows || (amd64 && windows_codex_connect && !native_distribution)

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antgroup/ai-vision/aivision-cli/internal/config"
)

func testCatalogCollector(t *testing.T) catalogCollector {
	t.Helper()
	var entry catalogCollector
	err := json.Unmarshal([]byte(fmt.Sprintf(`{"key":"codex","version":"0.3.19","version_change":{"previous":"0.3.17","current":"0.3.19"},
	"downloads":[{"platform":"darwin","arch":"arm64","target_filename":"cdxhooks","sha256":"%s","collection_modes":["full","privacy"]}],
	"update_policy":{"platform":"darwin","arch":"arm64","affected_versions":["0.3.18"],"collection_modes":["privacy"],"level":"recommended","reason":"Corrects privacy-mode collection."}}`, strings.Repeat("1", 64))), &entry)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestCollectorUpdateAssessment(t *testing.T) {
	cases := []struct {
		name, status string
		edit         func(*collectorUpdate, *catalogCollector)
	}{
		{"affected privacy", "recommended", nil},
		{"required privacy", "required", func(_ *collectorUpdate, e *catalogCollector) {
			e.Policy = bytes.Replace(e.Policy, []byte("recommended"), []byte("required"), 1)
		}},
		{"full mode", "unaffected", func(r *collectorUpdate, _ *catalogCollector) { r.CollectionMode = "full" }},
		{"different installed version", "unaffected", func(r *collectorUpdate, _ *catalogCollector) { r.InstalledVersion = "0.3.17" }},
		{"unchanged catalog target", "on_target", func(r *collectorUpdate, e *catalogCollector) {
			r.InstalledVersion = e.Version
			r.InstalledSHA256 = e.Downloads[0].SHA256
			e.Policy = nil
		}},
		{"version change alone", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Policy = nil }},
		{"no matching download", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Downloads[0].Arch = "x64" }},
		{"ambiguous download", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Downloads = append(e.Downloads, e.Downloads[0]) }},
		{"missing catalog checksum", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Downloads[0].SHA256 = "" }},
		{"same version different build", "unknown", func(r *collectorUpdate, e *catalogCollector) { r.InstalledVersion = e.Version }},
		{"version labels disagree", "unknown", func(r *collectorUpdate, e *catalogCollector) { r.InstalledSHA256 = e.Downloads[0].SHA256 }},
		{"extra selector", "unknown", func(_ *collectorUpdate, e *catalogCollector) {
			e.Policy = bytes.Replace(e.Policy, []byte(`"level":`), []byte(`"new_scope":true,"level":`), 1)
		}},
		{"unsupported target mode", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Downloads[0].CollectionModes = []string{"full"} }},
		{"policy would downgrade", "unknown", func(_ *collectorUpdate, e *catalogCollector) { e.Version = "0.3.9" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := collectorUpdate{Platform: "darwin", Arch: "arm64", InstalledVersion: "0.3.18", InstalledSHA256: strings.Repeat("0", 64), CollectionMode: "privacy", Status: "unknown"}
			e := testCatalogCollector(t)
			if tc.edit != nil {
				tc.edit(&r, &e)
			}
			err := r.assess(e)
			if r.Status != tc.status || (err != nil) != (tc.status == "unknown") {
				t.Fatalf("status=%s err=%v", r.Status, err)
			}
		})
	}
}

// The receipt, saved profile, insecure local server and Mach-O header are fixtures.
// Exercise path resolution, platform verification and the public-only wire contract.
func TestCollectorUpdateLocalEvidenceAndPublicCatalog(t *testing.T) {
	requests := 0
	entry := testCatalogCollector(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "GET" || r.URL.String() != "/api/public/onboarding/catalog.json" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"agents": []catalogCollector{entry}}})
	}))
	defer server.Close()
	t.Setenv(config.EnvConfigDir, t.TempDir())
	dir := t.TempDir()
	managed := filepath.Join(dir, "aivision", "codex")
	hook := filepath.Join(managed, "versions", "test", "hooks", "cdxhooks")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	var image bytes.Buffer
	if err := binary.Write(&image, binary.LittleEndian, macho.FileHeader{Magic: macho.Magic64, Cpu: macho.CpuArm64, Type: macho.TypeExec}); err != nil {
		t.Fatal(err)
	}
	image.Write(make([]byte, 4))
	if err := os.WriteFile(hook, image.Bytes(), 0700); err != nil {
		t.Fatal(err)
	}
	record := map[string]any{"agent": "codex", "version": "0.3.18", "sha256": fmt.Sprintf("%x", sha256.Sum256(image.Bytes())), "installed_path": hook}
	ingest := map[string]any{"base_url": server.URL, "space_id": "space", "agent_uuid": "agent", "agent": "codex", "agent_credential": "secret-never-send", "collection_mode": "privacy"}
	write := func(name string, obj any) {
		body, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(managed, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("installation.json", record)
	write("ingest.json", ingest)
	profiles, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	profiles.Set("pilot", config.Profile{Endpoint: "https://unused.invalid", SpaceID: "space", SpaceKey: "secret-never-send", Cookies: []config.Cookie{{URL: server.URL, Value: http.Cookie{Name: "session", Value: "secret-never-send"}}}, Spaces: map[string]config.SpaceContext{"space": {Agents: map[string]config.AgentContext{"codex": {UUID: "agent", BaseURL: server.URL, ConfigDir: dir}}}}})
	if err := profiles.Save(); err != nil {
		t.Fatal(err)
	}
	check := func(configDir, status string) {
		t.Helper()
		result := collectorUpdate{Agent: "codex", Platform: "darwin", Arch: "arm64", Status: "unknown"}
		err := result.check(context.Background(), "pilot", configDir)
		if result.Status != status || (err != nil) != (status == "unknown") {
			t.Fatalf("status=%s err=%v", result.Status, err)
		}
		b, _ := json.Marshal(result)
		if bytes.Contains(b, []byte("secret-never-send")) {
			t.Fatal("credential appeared in output")
		}
	}
	check("", "recommended")
	if requests != 1 {
		t.Fatalf("catalog requests = %d", requests)
	}
	check(t.TempDir(), "unknown")
	ingest["collection_mode"] = "full"
	write("ingest.json", ingest)
	check("", "unaffected")
	ingest["collection_mode"] = ""
	write("ingest.json", ingest)
	check("", "unknown")
	ingest["collection_mode"] = "privacy"
	ingest["base_url"] = "https://wrong-deployment.test"
	write("ingest.json", ingest)
	check("", "unknown")
	if err := os.WriteFile(hook, []byte("corrupt"), 0700); err != nil {
		t.Fatal(err)
	}
	check("", "unknown")
	if requests != 2 {
		t.Fatalf("missing evidence made unexpected network requests: %d", requests)
	}
}
