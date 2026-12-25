package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func useBoxes(t *testing.T) {
	list, err := parseBoxes([]byte(`[{"name":"B300-node4","aka":["node-4","node4"]},{"name":"b300-node3","aka":["node-3"]}]`))
	if err != nil {
		t.Fatal(err)
	}
	setBoxes(list)
	t.Cleanup(func() { setBoxes(nil) })
}

func TestOneNamePerBox(t *testing.T) {
	useBoxes(t)
	for in, want := range map[string]string{
		"node-4:2,3": "b300-node4:2,3", "gpu-b300-node4:7": "b300-node4:7", "GPU-Node-4:0": "b300-node4:0", "b300-node4": "b300-node4",
		"node-3:cpu-Sidon": "b300-node3:cpu-Sidon", "gpu-1024:4-6": "gpu-1024:4-6", "youtube": "youtube", " node-4 ": "b300-node4",
	} {
		if got := canonRes(in); got != want {
			t.Errorf("canonRes(%q) = %q, want %q", in, got, want)
		}
	}
	if !clash("node-4:2-3", "gpu-b300-node4:3") || clash("node-4:2-3", "gpu-b300-node4:4") || clash("node-4:2", "node-3:2") || !clash("gpu-b300-node4", "node-4:0") {
		t.Error("two names of one box must clash like one name")
	}
	if !onHost("b300-node4:0-3", "node-4", "2") || onHost("b300-node4:0-3", "node-4", "5") {
		t.Error("onHost does not know the box's other names")
	}
	at := time.Now().Add(-time.Hour)
	uses := resUses([]resEvent{{"s", "a", "claimed", "gpu-b300-node4:2 until " + at.Add(3*time.Hour).Format("01-02 15:04"), at}, {"s", "a", "released", "node-4:2: by a", at.Add(30 * time.Minute)}}, nil, time.Now())
	if len(uses) != 1 || uses[0].Resource != "b300-node4:2" || uses[0].To.Sub(uses[0].From) != 30*time.Minute {
		t.Errorf("history under two names: %+v", uses)
	}
	for _, bad := range []string{`{`, `[{"aka":["x"]}]`, `[{"name":"a:1"}]`, `[{"name":"a","aka":["c"]},{"name":"b","aka":["C"]}]`} {
		if _, err := parseBoxes([]byte(bad)); err == nil {
			t.Errorf("parseBoxes(%s) should fail", bad)
		}
	}
}

const smiOut = `Welcome to the box, enjoy
0, GPU-a, 30916, 275040, 0
1, GPU-b, 31302, 275040, 0
2, GPU-c, 49384, 275040, 69
3, GPU-d, 4, 275040, 0
==apps
GPU-a, 100, 30900
GPU-b, 200, 66
GPU-b, 201, 10784
GPU-b, 202, 10784
GPU-c, 300, 49352
==ps
  100     1 root     90000 /usr/bin/python3 -m uvicorn app.main:app --host 127.0.0.1 --api-key sk-secret
  200     1 root     1500000 nvidia-cuda-mps-server
  201   250 root     1000 /usr/local/bin/python -c from multiprocessing.spawn import spawn_main; spawn_main(tracker_fd=4)
  202   250 root     1000 /usr/local/bin/python -c from multiprocessing.spawn import spawn_main; spawn_main(tracker_fd=4)
  300     1 scicom   86 /root/sats/.venv/bin/python /root/sats/train_diar.py --hf_token hf_secret
  250     1 root     1001 /usr/local/bin/python eot_server.py --port 80
`

func TestParseGPUs(t *testing.T) {
	gpus, err := parseGPUs(smiOut)
	if err != nil || len(gpus) != 4 {
		t.Fatalf("parseGPUs: %v %+v", err, gpus)
	}
	var got []string
	for _, g := range gpus {
		if g.Busy {
			got = append(got, g.what())
		}
	}
	if s := strings.Join(got, "; "); s != "app.main, 30 GB; eot_server, 31 GB; train_diar, 48 GB" {
		t.Errorf("what runs on them: %s", s)
	}
	if gpus[3].Busy || gpus[0].Apps[0].Secs != 90000 || gpus[2].Apps[0].User != "scicom" {
		t.Errorf("states: %+v", gpus)
	}
	if _, err := parseGPUs("nvidia-smi: command not found"); err == nil {
		t.Error("no GPUs listed is an error")
	}
	for _, c := range [][3]string{
		{"VLLM::EngineCore", "/usr/bin/python3 /usr/local/bin/vllm serve Scicom-intl/Whisper-Large-V3-TM --api-key sk-secret", "vllm Whisper-Large-V3-TM"},
		{"/usr/bin/python3 -m uvicorn app.main:app --port 9100", "python3 -m app.serve_fused", "app.serve_fused"},
		{"VLLM::EngineCore", "python3 /usr/local/bin/vllm serve org/A-Very-Long-Name --served-model-name org/whisper --port 1", "vllm whisper"},
		{"python -m app.main", "/var/lib/k3s/bin/containerd-shim-runc-v2 -id x", "app.main"},
		{"python -c from multiprocessing.spawn import spawn_main", "python -m serve --checkpoint /models/eot-wait --threshold 0.9", "serve eot-wait"},
		{"python -c x", "bash run.sh", "a process"},
		{"python3 train.py --model=meta/Llama-4 --hf_token hf_secret", "", "train Llama-4"},
	} {
		if got := procLabel(c[0], c[1]); got != c[2] {
			t.Errorf("procLabel(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	for args, want := range map[string]string{
		"VLLM::EngineCore": "VLLM::EngineCore", "/usr/local/bin/python /usr/local/bin/uvicorn stt_api.main:app --port 1": "stt_api.main",
		"python -u train.py": "train", "python3 -m fer --embed-model Q": "fer", "python -c import os": "", "python sk-ant-0123456789012345678901234567890123456789": "", "": "",
	} {
		if got := procName(args); got != want {
			t.Errorf("procName(%q) = %q, want %q", args, got, want)
		}
	}
}

func TestBusyWithoutAClaim(t *testing.T) {
	useBoxes(t)
	gpus, _ := parseGPUs(smiOut)
	boxes := []boxState{{Box: "b300-node4", At: time.Now(), GPUs: gpus}}
	locks := []Lock{{Resource: "node-4:2"}}
	if got := gpuUseText(boxes, locks, ""); got != "b300-node4: GPU 0 (app.main, 30 GB), 1 (eot_server, 31 GB)\n" {
		t.Errorf("all: %q", got)
	}
	if got := gpuUseText(boxes, locks, "gpu-b300-node4:1-3"); got != "b300-node4: GPU 1 (eot_server, 31 GB)\n" {
		t.Errorf("one claim: %q", got)
	}
	boxes[0].At = time.Now().Add(-time.Hour)
	if got := gpuUseText(boxes, locks, ""); got != "" {
		t.Errorf("an old reading says nothing about now: %q", got)
	}
}

func TestRenameBoxes(t *testing.T) {
	dsn := os.Getenv("AA_TEST_DSN")
	if dsn == "" {
		t.Skip("AA_TEST_DSN not set")
	}
	ctx := context.Background()
	if err := ensureDatabase(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(ctx, dsn, "unit")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &Session{ID: "11111111-0000-0000-0000-00000000b0a1", Name: "box-a"}
	b := &Session{ID: "11111111-0000-0000-0000-00000000b0b2", Name: "box-b"}
	for _, s := range []*Session{a, b} {
		if err := st.Exec(ctx, `INSERT INTO sessions (id, name, machine, status) VALUES ($1,$2,'t','idle') ON CONFLICT DO NOTHING`, s.ID, s.Name); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _ = st.Exec(ctx, `DELETE FROM sessions WHERE id IN ($1,$2)`, a.ID, b.ID) }()
	for _, c := range []struct {
		s   *Session
		res string
		d   time.Duration
	}{{a, "node-4:2", time.Hour}, {a, "gpu-b300-node4:2", 3 * time.Hour}, {b, "gpu-b300-node4:5", time.Hour}} {
		if _, held, err := st.claim(ctx, c.s, c.res, "", "", c.d, false); err != nil || len(held) > 0 {
			t.Fatal(c.res, held, err)
		}
	}
	useBoxes(t)
	if err := st.renameBoxes(ctx); err != nil {
		t.Fatal(err)
	}
	locks, _ := st.locks(ctx)
	var got []string
	for _, l := range locks {
		if l.SessionID == a.ID || l.SessionID == b.ID {
			got = append(got, l.Resource)
			if l.Resource == "b300-node4:2" && time.Until(l.ExpiresAt) < 2*time.Hour {
				t.Error("the longer of two claims on one thing must stay")
			}
		}
	}
	if strings.Join(got, " ") != "b300-node4:2 b300-node4:5" {
		t.Errorf("after renaming: %v", got)
	}
	if _, held, err := st.claim(ctx, b, "node-4:2", "", "", time.Hour, false); err != nil || len(held) != 1 {
		t.Errorf("another name for a GPU that is taken must be refused: %v %v", held, err)
	}
}
