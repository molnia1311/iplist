package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file in manifests/ is named after the Kind it holds, in lowercase, and
// holds objects of that one Kind. A Kind that needs more than one file goes in
// a folder named after it with .d, singular: endpointmonitor.d/one.yml. That
// way what a file holds is known without opening it. A failure here says what
// to rename; fix the name, not the test.
func TestManifestsAreNamedAfterTheirKind(t *testing.T) {
	t.Parallel()
	for _, problem := range manifestNames(filepath.Join(repoRoot(t), "manifests")) {
		t.Error(problem)
	}
}

// manifestNames returns one message per way the directory breaks the naming.
func manifestNames(root string) []string {
	var problems []string
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{fmt.Sprintf("read manifests: %v", err)}
	}
	// placed remembers where each Kind is kept at the top level: a file or a .d folder.
	placed := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(root, name)
		switch {
		case entry.IsDir():
			kind, ok := folderKind(name)
			if !ok {
				problems = append(problems, fmt.Sprintf("manifests/%s: a folder in manifests/ is named after the one Kind it holds, with .d, singular, such as pipelinerollout.d", name))
				continue
			}
			files, folderProblems := manifestFolder(path, name)
			problems = append(problems, folderProblems...)
			if len(files) < 2 {
				problems = append(problems, fmt.Sprintf("manifests/%s holds %s: a .d folder is for a Kind that needs more than one; move the file up as manifests/%s.yml", name, count(len(files), "file"), kind))
			}
			for _, file := range files {
				for _, other := range kindsOrProblem(filepath.Join(path, file)) {
					if strings.ToLower(other) != kind {
						problems = append(problems, fmt.Sprintf("manifests/%s/%s holds a %s: a .d folder holds one Kind, the one in its name", name, file, other))
					}
				}
			}
			problems = append(problems, clash(placed, kind, name)...)
			placed[kind] = name
		case isManifest(name):
			kinds := kindsOrProblem(path)
			if len(kinds) == 0 {
				problems = append(problems, fmt.Sprintf("manifests/%s: no Kind found in it", name))
				continue
			}
			kind := strings.ToLower(kinds[0])
			for _, other := range kinds[1:] {
				if strings.ToLower(other) != kind {
					problems = append(problems, fmt.Sprintf("manifests/%s holds both a %s and a %s: a file holds objects of one Kind; split it into one file per Kind", name, kinds[0], other))
				}
			}
			if want := kind + filepath.Ext(name); name != want {
				problems = append(problems, fmt.Sprintf("manifests/%s holds a %s: name it manifests/%s, after the Kind in lowercase", name, kinds[0], want))
			}
			problems = append(problems, clash(placed, kind, name)...)
			placed[kind] = name
		}
	}
	return problems
}

// clash reports a Kind kept in two places at the top level.
func clash(placed map[string]string, kind, name string) []string {
	if other, ok := placed[kind]; ok {
		return []string{fmt.Sprintf("manifests/%s and manifests/%s both hold a %s: a Kind with more than one file goes in manifests/%s.d, and nowhere else", other, name, kind, kind)}
	}
	return nil
}

// manifestFolder returns the manifest files directly in a .d folder, and one
// message per folder nested deeper, which has no place there.
func manifestFolder(path, name string) ([]string, []string) {
	var files []string
	var problems []string
	entries, _ := os.ReadDir(path)
	for _, entry := range entries {
		switch {
		case entry.IsDir():
			problems = append(problems, fmt.Sprintf("manifests/%s/%s: folders do not nest; manifests/<kind>.d holds files", name, entry.Name()))
		case isManifest(entry.Name()):
			files = append(files, entry.Name())
		}
	}
	return files, problems
}

// folderKind reads the Kind out of a .d folder's name, and reports whether the
// name is one.
func folderKind(name string) (string, bool) {
	kind, ok := strings.CutSuffix(name, ".d")
	if ok {
		ok = kind != ""
	}
	if !ok {
		return "", false
	}
	for _, r := range kind {
		lower, digit := r >= 'a' && r <= 'z', r >= '0' && r <= '9'
		if !lower && !digit && r != '-' {
			return "", false
		}
	}
	return kind, true
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func isManifest(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yml" || ext == ".yaml"
}

// kindsOrProblem returns the Kind of every document in a manifest file, or the
// problem that stopped it from doing so.
func kindsOrProblem(path string) []string {
	kinds, err := kindsIn(path)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	return kinds
}

// kindsIn reads the Kind of every document in a YAML file from the lines that
// start one, without parsing the whole file. A document that says something
// and names no Kind is an error.
func kindsIn(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var kinds []string
	kind, says := "", false
	end := func() error {
		if kind == "" && says {
			return fmt.Errorf("a document in it names no Kind")
		}
		if kind != "" {
			kinds = append(kinds, kind)
		}
		kind, says = "", false
		return nil
	}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			if err := end(); err != nil {
				return nil, err
			}
			continue
		}
		if k, ok := strings.CutPrefix(line, "kind:"); ok {
			kind, says = strings.Trim(strings.TrimSpace(k), `"'`), true
			continue
		}
		if text := strings.TrimSpace(line); text != "" && !strings.HasPrefix(text, "#") {
			says = true
		}
	}
	if err := end(); err != nil {
		return nil, err
	}
	return kinds, scanner.Err()
}

func TestManifestNames(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		files map[string]string // path under manifests/, or "" for a folder
		want  []string
	}{
		"one file per Kind, named after it": {
			files: map[string]string{"rollout.yml": "kind: Rollout\n", "service.yaml": "kind: Service\n"},
		},
		"a file may hold several documents of one Kind": {
			files: map[string]string{"configmap.yml": "kind: ConfigMap\nmetadata:\n  name: a\n---\nkind: ConfigMap\n"},
		},
		"a Kind with several files goes in a singular .d folder": {
			files: map[string]string{"endpointmonitor.d": "", "endpointmonitor.d/one.yml": "kind: EndpointMonitor\n", "endpointmonitor.d/two.yml": "kind: EndpointMonitor\n"},
		},
		"files that are not manifests are left alone": {
			files: map[string]string{"rollout.yml": "kind: Rollout\n", "README.md": "not a manifest"},
		},
		"a file is named after its Kind": {
			files: map[string]string{"pipeline.yml": "kind: PipelineRollout\n"},
			want:  []string{"manifests/pipeline.yml holds a PipelineRollout: name it manifests/pipelinerollout.yml, after the Kind in lowercase"},
		},
		"two files of one Kind": {
			files: map[string]string{"a.yml": "kind: Deployment\n", "b.yml": "kind: Deployment\n"},
			want:  []string{"manifests/a.yml and manifests/b.yml both hold a deployment: a Kind with more than one file goes in manifests/deployment.d, and nowhere else"},
		},
		"a file with two Kinds": {
			files: map[string]string{"web.yml": "kind: Service\n---\nkind: Ingress\n"},
			want:  []string{"manifests/web.yml holds both a Service and a Ingress: a file holds objects of one Kind; split it into one file per Kind"},
		},
		"a file without a Kind": {
			files: map[string]string{"x.yml": "# a comment\n", "y.yml": "apiVersion: v1\nmetadata:\n  name: y\n"},
			want:  []string{"manifests/x.yml: no Kind found in it", "names no Kind"},
		},
		"a folder that is not a .d folder": {
			files: map[string]string{"extra": "", "extra/a.yml": "kind: Service\n"},
			want:  []string{"manifests/extra: a folder in manifests/ is named after the one Kind it holds, with .d, singular, such as pipelinerollout.d"},
		},
		"a folder named in the plural": {
			files: map[string]string{"pipelinerollouts.d": "", "pipelinerollouts.d/a.yml": "kind: PipelineRollout\n", "pipelinerollouts.d/b.yml": "kind: PipelineRollout\n"},
			want:  []string{"manifests/pipelinerollouts.d/a.yml holds a PipelineRollout: a .d folder holds one Kind, the one in its name"},
		},
		"a .d folder for one file": {
			files: map[string]string{"service.d": "", "service.d/one.yml": "kind: Service\n"},
			want:  []string{"manifests/service.d holds 1 file: a .d folder is for a Kind that needs more than one; move the file up as manifests/service.yml"},
		},
		"a .d folder that is empty": {
			files: map[string]string{"service.d": ""},
			want:  []string{"manifests/service.d holds 0 files:"},
		},
		"a foreign Kind in a .d folder": {
			files: map[string]string{"service.d": "", "service.d/a.yml": "kind: Service\n", "service.d/b.yml": "kind: Deployment\n"},
			want:  []string{"manifests/service.d/b.yml holds a Deployment: a .d folder holds one Kind, the one in its name"},
		},
		"a folder nested in a .d folder": {
			files: map[string]string{"service.d": "", "service.d/a.yml": "kind: Service\n", "service.d/b.yml": "kind: Service\n", "service.d/deeper": ""},
			want:  []string{"manifests/service.d/deeper: folders do not nest; manifests/<kind>.d holds files"},
		},
		"a Kind both loose and in a .d folder": {
			files: map[string]string{"service.yml": "kind: Service\n", "service.d": "", "service.d/a.yml": "kind: Service\n", "service.d/b.yml": "kind: Service\n"},
			want:  []string{"manifests/service.d and manifests/service.yml both hold a service"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for path, content := range tc.files {
				full := filepath.Join(root, path)
				if content == "" {
					if err := os.MkdirAll(full, 0o750); err != nil {
						t.Fatalf("make a folder: %v", err)
					}
					continue
				}
				if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
					t.Fatalf("make a folder: %v", err)
				}
				if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
					t.Fatalf("write a file: %v", err)
				}
			}
			got := manifestNames(root)
			if len(tc.want) == 0 {
				if len(got) != 0 {
					t.Fatalf("problems = %q, want none", got)
				}
				return
			}
			joined := strings.Join(got, "\n")
			for _, want := range tc.want {
				if !strings.Contains(joined, want) {
					t.Errorf("problems = %q, want one that says %q", got, want)
				}
			}
		})
	}
}

func TestKindsInReadsWhatIsThere(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "x.yml")
	for content, want := range map[string][]string{
		"kind: Deployment\n":                         {"Deployment"},
		"---\nkind: \"Deployment\"\n---\n":           {"Deployment"},
		"kind: 'Deployment'\nmetadata:\n  name: x\n": {"Deployment"},
		"---\nkind: A\n---\nkind: B\n---\n":          {"A", "B"},
		"":                                           nil,
		"# only a comment\n":                         nil,
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		got, err := kindsIn(file)
		if err != nil || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("kindsIn(%q) = %q, %v; want %q", content, got, err, want)
		}
	}
	if _, err := kindsIn(file + ".missing"); err == nil {
		t.Error("kindsIn of a missing file succeeded, want an error")
	}
	if got := manifestNames(file + ".missing"); len(got) != 1 || !strings.Contains(got[0], "read manifests") {
		t.Errorf("manifestNames of a missing folder = %q, want one problem about reading it", got)
	}
	if _, ok := folderKind(".d"); ok {
		t.Error("folderKind accepts a folder named only .d")
	}
	if kind, ok := folderKind("PipelineRollout.d"); ok || kind != "" {
		t.Error("folderKind accepts a folder with capitals in its name")
	}
	if _, ok := folderKind("pipelinerollout"); ok {
		t.Error("folderKind accepts a folder without .d")
	}
	if !isManifest("a.YAML") || isManifest("a.json") {
		t.Error("isManifest does not pick out YAML files")
	}
	if got := count(2, "file"); got != "2 files" {
		t.Errorf("count(2, file) = %q", got)
	}
}
