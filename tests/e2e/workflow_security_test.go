// Copyright The Orca Authors
// SPDX-License-Identifier: Apache-2.0

package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestPublicWorkflows(t *testing.T) {
	const dir = "../../.github/workflows"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != "ci.yml" || entries[1].Name() != "release-dry-run.yml" {
		t.Fatalf("review new workflow permissions: %v", entries)
	}
	pinned := regexp.MustCompile(`@[0-9a-f]{40}$`)
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Permissions map[string]string `json:"permissions"`
			Jobs        map[string]struct {
				Permissions any    `json:"permissions"`
				Environment any    `json:"environment"`
				RunsOn      string `json:"runs-on"`
				Timeout     int    `json:"timeout-minutes"`
				Steps       []struct {
					Uses string         `json:"uses"`
					With map[string]any `json:"with"`
				} `json:"steps"`
			} `json:"jobs"`
		}
		if err := yaml.Unmarshal(data, &workflow); err != nil {
			t.Fatal(err)
		}
		if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" || len(workflow.Jobs) == 0 {
			t.Errorf("%s must run with read-only contents access", entry.Name())
		}
		for _, key := range []string{"secrets.", "vars.", "pull_request_target:", "workflow_run:", "issue_comment:"} {
			if strings.Contains(strings.ToLower(string(data)), key) {
				t.Errorf("%s contains %s", entry.Name(), key)
			}
		}
		for id, job := range workflow.Jobs {
			if job.Permissions != nil || job.Environment != nil || job.RunsOn != "ubuntu-latest" || job.Timeout <= 0 {
				t.Errorf("unexpected job configuration in %s/%s", entry.Name(), id)
			}
			for _, step := range job.Steps {
				if step.Uses != "" && !pinned.MatchString(step.Uses) {
					t.Errorf("unpinned action %s", step.Uses)
				}
				if strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["persist-credentials"] != false {
					t.Error("checkout must not persist credentials")
				}
				if strings.HasPrefix(step.Uses, "docker/build-push-action@") && step.With["push"] != false {
					t.Error("image checks must explicitly disable publishing")
				}
			}
		}
	}
}

func TestManagedAgentsUsePreloadedImages(t *testing.T) {
	values, err := os.ReadFile("managed-agents-values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Images map[string]struct {
			PullPolicy string `json:"pullPolicy"`
		} `json:"images"`
	}
	if err := yaml.Unmarshal(values, &v); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"registry", "harness", "aiGateway"} {
		if v.Images[name].PullPolicy != "Never" {
			t.Fatalf("%s must use preloaded image", name)
		}
	}
}

func TestLoadBackendImagesCleansCredentials(t *testing.T) {
	for _, fail := range []string{"none", "login", "pull", "kind"} {
		t.Run(fail, func(t *testing.T) {
			dir := t.TempDir()
			mock := `#!/usr/bin/env bash
set -euo pipefail
command=${0##*/}
echo "$command $*" >> "$TEST_LOG"
if [[ "$command" == gh ]]; then echo test-bot; exit; fi
if [[ "$command" == kind ]]; then
  [[ -z "${GH_TOKEN:-}" && -z "${DOCKER_CONFIG:-}" ]]
  [[ ! -e "$(cat "$TEST_CONFIG")" ]]
  [[ "$FAIL" != kind ]]
  exit
fi
[[ -n "$DOCKER_CONFIG" && -d "$DOCKER_CONFIG" ]]
echo "$DOCKER_CONFIG" > "$TEST_CONFIG"
if [[ "$1" == login ]]; then
  [[ "$(cat)" == synthetic-token ]]
  echo synthetic-token > "$DOCKER_CONFIG/config.json"
else
  [[ -z "${GH_TOKEN:-}" ]]
fi
[[ "$FAIL" != "$1" ]]
`
			for _, name := range []string{"gh", "docker", "kind"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "load-backend-images.sh")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "GH_TOKEN=synthetic-token", "KIND_CLUSTER_NAME=test", "REGISTRY_IMAGE=registry:pin", "REGISTRY_RESOLVED_IMAGE=registry@sha256:abc", "HARNESS_IMAGE=harness:pin", "HARNESS_RESOLVED_IMAGE=harness@sha256:def", "GATEWAY_IMAGE=ghcr.io/test/gateway:pin", "TEST_LOG="+dir+"/log", "TEST_CONFIG="+dir+"/config-path", "FAIL="+fail)
			out, err := cmd.CombinedOutput()
			if (err == nil) != (fail == "none") {
				t.Fatalf("unexpected result: %v %s", err, out)
			}
			config, err := os.ReadFile(filepath.Join(dir, "config-path"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(strings.TrimSpace(string(config))); !os.IsNotExist(err) {
				t.Fatal("Docker auth directory was not removed")
			}
			log, err := os.ReadFile(filepath.Join(dir, "log"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(log), "synthetic-token") || strings.Contains(string(out), "synthetic-token") {
				t.Fatal("secret exposed in arguments/output")
			}
			if fail == "none" {
				for _, line := range []string{"docker pull --platform linux/amd64 registry@sha256:abc", "docker tag registry@sha256:abc registry:pin", "docker pull --platform linux/amd64 harness@sha256:def", "docker tag harness@sha256:def harness:pin", "kind load docker-image --name test registry:pin harness:pin ghcr.io/test/gateway:pin"} {
					if !strings.Contains(string(log), line) {
						t.Errorf("missing %s", line)
					}
				}
			}
		})
	}
}
