package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"registry-sync/internal/model"
)

func exampleNotice(state string) model.Notification {
	finished := time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC)
	total, first, second := 42*time.Second, 32*time.Second, 7*time.Second
	n := model.Notification{
		BatchID: 14, State: state, Source: model.NoticeRegistry{ID: "source", Host: "source.example"},
		Image: "source.example/tools/app:v2", Digest: "sha256:" + strings.Repeat("0123456789abcdef", 4),
		Duration: &total, FinishedAt: &finished,
		Targets: []model.NoticeTarget{
			{Registry: model.NoticeRegistry{ID: "east", Host: "east.example"}, Image: "east.example/team/app:v2", State: "succeeded", Attempts: 1, Duration: &first},
			{Registry: model.NoticeRegistry{ID: "west", Host: "west.example:5443"}, Image: "west.example:5443/team_a/app:v2", State: "skipped", Attempts: 1, Duration: &second},
		},
	}
	switch state {
	case "partial_failed":
		n.Targets[0].State, n.Targets[0].ErrorCode, n.Targets[0].Attempts = "failed", "timeout", 3
	case "failed":
		n.Targets[0].State, n.Targets[0].ErrorCode, n.Targets[0].Attempts = "failed", "registry_forbidden", 2
		n.Targets[1].State, n.Targets[1].ErrorCode = "failed", "unknown_error"
	case "conflict":
		n.Targets[0].State, n.Targets[0].ErrorCode, n.Targets[0].Attempts, n.Targets[0].Duration = "failed", "destination_ownership_conflict", 0, nil
	case "recovered":
		n.RecoveredBatches, n.RecoveredChanged = []int64{10, 12}, true
	}
	return n
}

func TestRenderGolden(t *testing.T) {
	for _, tc := range []struct{ name, vendor, format string }{
		{"feishu-card", "feishu", ""}, {"dingtalk-markdown", "dingtalk", "native"},
		{"feishu-text", "feishu", "text"}, {"dingtalk-text", "dingtalk", "text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bytes.Buffer
			enc := json.NewEncoder(&got)
			enc.SetEscapeHTML(false)
			for _, state := range []string{"succeeded", "partial_failed", "failed", "conflict", "recovered"} {
				for _, style := range []string{"compact", "standard", "detailed"} {
					for _, lang := range []string{"zh-CN", "en-US"} {
						o := Options{Style: style, Format: tc.format, Language: lang, Timezone: "Asia/Taipei",
							SourceURLs: map[string]string{"source": "https://source.example/projects"},
							TargetURLs: map[string]string{"east": "https://east.example/projects", "west": "https://west.example:5443/projects"},
						}
						if err := enc.Encode(map[string]any{"case": state + "/" + style + "/" + lang, "payload": Render(exampleNotice(state), tc.vendor, o)}); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			path := filepath.Join("testdata", tc.name+".jsonl")
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if err := os.WriteFile(path, got.Bytes(), 0644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, got.Bytes()) {
				rows := bytes.Split(want, []byte("\n"))
				for i, line := range bytes.Split(got.Bytes(), []byte("\n")) {
					if i >= len(rows) || !bytes.Equal(rows[i], line) {
						t.Fatalf("%s differs on line %d, got %s", path, i+1, line)
					}
				}
				t.Fatalf("%s contains extra rows", path)
			}
		})
	}
}

func TestRenderOptionalFieldsAndRedaction(t *testing.T) {
	n := exampleNotice("failed")
	n.Targets = n.Targets[:1]
	n.Targets[0].Attempts = 0
	n.Targets[0].ErrorCode = "Bearer fixture-secret"
	negative := -time.Second
	n.Duration, n.Targets[0].Duration, n.FinishedAt = &negative, nil, nil
	n.Digest = ""
	got := RenderText(n, Options{Language: "en-US", Style: "detailed"})
	for _, hidden := range []string{"fixture-secret", "Retries", "Attempts", "duration", "Duration", "Finished at", "Digest"} {
		if strings.Contains(got, hidden) {
			t.Errorf("unexpected %q in %s", hidden, got)
		}
	}
	if !strings.Contains(got, "Unknown error (unknown_error)") {
		t.Fatalf("missing safe error: %s", got)
	}
	if SafeErrorCode("timeout") != "timeout" || SafeErrorCode("fixture-secret") != "unknown_error" {
		t.Fatal("incorrect error allowlist")
	}
	n = exampleNotice("recovered")
	n.RecoveredChanged = false
	if got := RenderText(n, Options{}); !strings.Contains(got, "镜像同步已恢复") || !strings.Contains(got, "已恢复此前失败批次：10, 12") {
		t.Fatalf("missing same-version recovery context: %s", got)
	}
	if got := RenderText(exampleNotice("succeeded"), Options{}); !strings.Contains(got, "2026-12-02T03:04:05Z") {
		t.Fatalf("default finish time is not UTC: %s", got)
	}
}

func TestRenderLinkScope(t *testing.T) {
	for _, raw := range []string{
		"http://source.example/projects", "https:///projects", "https://-bad.example/projects", "https://source.example:65536/projects",
		"https://credential@source.example/projects", "https://source.example/projects?", "https://source.example/projects?secret=x",
		"https://source.example/projects#", "https://source.example/projects#token", "https://oapi.dingtalk.com/robot/send",
		"https://open.feishu.cn/open-apis/%62ot/v2/hook/fixture-token", "https://source.example/webhook/fixture-token",
	} {
		if link := noticeLink(raw); link != "" {
			t.Errorf("accepted invalid link %q", link)
		}
	}
	n := exampleNotice("succeeded")
	n.Targets = append(n.Targets, n.Targets[0])
	o := Options{SourceURLs: map[string]string{"source": "https://source.example/projects"}, TargetURLs: map[string]string{
		"east": "https://east.example/projects", "west": "https://bad.example/projects?secret=x", "hidden": "https://hidden.example/projects",
	}}
	got, err := json.Marshal(Render(n, "feishu", o))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(got, []byte(`"tag":"button"`)) != 1 || bytes.Count(got, []byte("https://east.example/projects")) != 1 || bytes.Contains(got, []byte("bad.example")) || bytes.Contains(got, []byte("hidden.example")) {
		t.Fatalf("incorrect visible links: %s", got)
	}
	for _, vendor := range []string{"feishu", "dingtalk"} {
		for _, format := range []string{"native", "text"} {
			if vendor == "feishu" && format == "native" {
				continue
			}
			o.Format = format
			got, err = json.Marshal(Render(n, vendor, o))
			if err != nil || bytes.Contains(got, []byte("https://")) {
				t.Fatalf("unexpected links for %s/%s: %s (%v)", vendor, format, got, err)
			}
		}
	}
}

func TestRenderMarkdownEscaping(t *testing.T) {
	n := exampleNotice("succeeded")
	n.Image = "repo/app_tag:v1\n### [text](https://fixture.example) <at id=all>"
	for _, test := range []struct{ name, result string }{
		{"feishu", Render(n, "feishu", Options{})["card"].(map[string]any)["elements"].([]any)[0].(map[string]any)["text"].(map[string]string)["content"]},
		{"dingtalk", Render(n, "dingtalk", Options{})["markdown"].(map[string]string)["text"]},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !strings.Contains(test.result, "repo/app\\_tag:v1 \\#\\#\\# \\[text\\]\\(https://fixture.example\\) &lt;at id=all&gt;") {
				t.Fatalf("unescaped Markdown syntax: %s", test.result)
			}
		})
	}
	o := Options{Format: "text"}
	for vendor, text := range map[string]string{
		"feishu":   Render(n, "feishu", o)["content"].(map[string]string)["text"],
		"dingtalk": Render(n, "dingtalk", o)["text"].(map[string]string)["content"],
	} {
		if !strings.Contains(text, n.Image) || strings.Contains(text, `\_`) {
			t.Errorf("unexpected plain text for %s: %s", vendor, text)
		}
	}
}

func TestRenderMissingFieldsAndManyLinks(t *testing.T) {
	text := RenderText(model.Notification{State: "succeeded"}, Options{Language: "en-US"})
	for _, field := range []string{"Image:", "Source:", "Batch:", "Succeeded/Total:", "Finished at:", "Digest:"} {
		if strings.Contains(text, field) {
			t.Errorf("empty field %q exposed: %s", field, text)
		}
	}
	n := exampleNotice("succeeded")
	o := Options{TargetURLs: map[string]string{}}
	n.Targets = nil
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("target%d", i)
		n.Targets = append(n.Targets, model.NoticeTarget{Registry: model.NoticeRegistry{ID: id, Host: id + ".example"}, State: "succeeded"})
		o.TargetURLs[id] = "https://" + id + ".example/projects"
	}
	card := Render(n, "feishu", o)["card"].(map[string]any)
	buttons := 0
	for _, element := range card["elements"].([]any) {
		row := element.(map[string]any)
		if row["tag"] != "action" {
			continue
		}
		actions := row["actions"].([]any)
		if len(actions) > 5 {
			t.Fatal("too many buttons in one action row")
		}
		buttons += len(actions)
	}
	if buttons != 7 {
		t.Fatalf("missing target links: %d", buttons)
	}
}

func TestNativeNoticeLayout(t *testing.T) {
	for _, test := range []struct{ state, color, count, icon string }{
		{"succeeded", "green", "2/2", "✅"},
		{"partial_failed", "orange", "1/2", "❌"},
		{"failed", "red", "0/2", "❌"},
		{"conflict", "orange", "1/2", "⚠️"},
		{"recovered", "green", "2/2", "✅"},
	} {
		t.Run(test.state, func(t *testing.T) {
			n := exampleNotice(test.state)
			if test.state == "conflict" {
				n.Targets[0].State = "conflict"
			}
			o := Options{Timezone: "Asia/Shanghai", SourceURLs: map[string]string{"source": "https://source.example/projects"}}
			card := Render(n, "feishu", o)["card"].(map[string]any)
			header := card["header"].(map[string]any)
			if header["template"] != test.color || !strings.Contains(header["title"].(map[string]string)["content"], test.count) {
				t.Fatalf("wrong status header: %+v", header)
			}
			payload, err := json.Marshal(card)
			if err != nil {
				t.Fatal(err)
			}
			for _, expected := range []string{"tools/app", "east.example/team/app:v2", "west.example:5443/team", "同步结果", "2026-12-02 11:04:05 (Asia/Shanghai)", n.Digest, "查看镜像源仓库", `"text_align":"right"`, test.icon} {
				if !bytes.Contains(payload, []byte(expected)) {
					t.Errorf("missing %q in %s", expected, payload)
				}
			}
			for _, hidden := range []string{"source.example/tools/app"} {
				if bytes.Contains(payload, []byte(hidden)) {
					t.Errorf("repeated registry prefix %q", hidden)
				}
			}
			var durations []string
			for _, target := range n.Targets {
				if target.Duration != nil {
					durations = append(durations, target.Duration.String())
				}
			}
			matched := 0
			for _, element := range card["elements"].([]any) {
				row := element.(map[string]any)
				if row["tag"] != "column_set" {
					continue
				}
				columns := row["columns"].([]any)
				left := columns[0].(map[string]any)
				if left["weight"] != 4 {
					continue
				}
				right := columns[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
				if matched >= len(durations) || right["text_align"] != "right" || right["content"] != durations[matched] {
					t.Fatalf("target duration is not right aligned: %+v", row)
				}
				matched++
			}
			if matched != len(durations) {
				t.Fatalf("incorrect timed target rows: %d", matched)
			}
			markdown := Render(n, "dingtalk", o)["markdown"].(map[string]string)["text"]
			for _, expected := range []string{test.count, "**tools/app**", "**同步结果**", test.icon, "Asia/Shanghai"} {
				if !strings.Contains(markdown, expected) {
					t.Errorf("missing Markdown hierarchy %q: %s", expected, markdown)
				}
			}
		})
	}
}

func TestFullDigestLayout(t *testing.T) {
	for _, style := range []string{"compact", "standard", "detailed"} {
		for _, language := range []string{"zh-CN", "en-US"} {
			n := exampleNotice("succeeded")
			o := Options{Style: style, Language: language}
			for _, vendor := range []string{"feishu", "dingtalk"} {
				for _, format := range []string{"native", "text"} {
					o.Format = format
					payload, err := json.Marshal(Render(n, vendor, o))
					if err != nil || !bytes.Contains(payload, []byte("sha256:012345…abcdef")) || !bytes.Contains(payload, []byte(n.Digest)) {
						t.Fatalf("missing summary/full Digest in %s/%s/%s/%s: %s (%v)", vendor, format, style, language, payload, err)
					}
				}
			}
			if len(n.Digest) != 71 || !strings.Contains(RenderText(n, o), "\nDigest\nsha256:012345…abcdef\n") || !strings.Contains(RenderText(n, o), "\n"+n.Digest+"\n") {
				t.Fatalf("incomplete text Digest for %s/%s", style, language)
			}
			elements, markdown := nativeNotice(n, o)
			expected := "Digest\nsha256:012345…abcdef"
			if !strings.Contains(markdown, expected) || !strings.Contains(markdown, "\n"+n.Digest) {
				t.Fatalf("incomplete DingTalk Digest: %s", markdown)
			}
			found := false
			for _, element := range elements {
				block := element.(map[string]any)
				if block["tag"] != "column_set" {
					continue
				}
				columns := block["columns"].([]any)
				left, right := columns[0].(map[string]any), columns[1].(map[string]any)
				label := left["elements"].([]any)[0].(map[string]any)
				if label["content"] != "Digest" {
					continue
				}
				content := right["elements"].([]any)[0].(map[string]any)
				if left["width"] != "auto" || left["weight"] != nil || right["width"] != "weighted" || right["weight"] != 1 || content["text_align"] != "right" || content["content"] != shortDigest(n.Digest) {
					t.Fatalf("wrong Digest columns: %+v", block)
				}
				found = true
			}
			if !found {
				t.Fatal("Feishu Digest must use auto label and weighted right-aligned short value")
			}
		}
	}
	n := exampleNotice("succeeded")
	n.Digest = "sha256:`\n<at id=all>"
	_, markdown := nativeNotice(n, Options{})
	if strings.Contains(markdown, "<at id=all>") || strings.Contains(markdown, "\n`sha256:") {
		t.Fatalf("unsafe Digest interpreted as code: %s", markdown)
	}
}

func TestDigestSummaryAndSourceRow(t *testing.T) {
	n := exampleNotice("succeeded")
	for _, test := range []struct{ input, expected string }{
		{n.Digest, "sha256:012345…abcdef"},
		{"sha256:" + strings.Repeat("A", 64), "sha256:AAAAAA…AAAAAA"},
		{"sha256:short", "sha256:short"}, {"sha256:" + strings.Repeat("z", 64), "sha256:" + strings.Repeat("z", 64)},
	} {
		if got := shortDigest(test.input); got != test.expected {
			t.Fatalf("shortDigest(%q)=%q, want %q", test.input, got, test.expected)
		}
	}
	if len([]rune(shortDigest(n.Digest))) != 20 {
		t.Fatal("summary must contain sha256 prefix, first and last six hexadecimal digits and one ellipsis")
	}
	for _, sourceURL := range []string{"https://source.example/projects", "https://source.example/path(with)apostrophe'", "", "https://source.example/webhook/secret"} {
		card := Render(n, "feishu", Options{SourceURLs: map[string]string{n.Source.ID: sourceURL}})["card"].(map[string]any)
		elements := card["elements"].([]any)
		found := false
		for index, element := range elements {
			row := element.(map[string]any)
			if row["tag"] != "note" {
				continue
			}
			found = true
			if row["elements"].([]any)[0].(map[string]string)["content"] != n.Digest {
				t.Fatal("full plain-text Digest missing from full-width note")
			}
			columns := elements[index-1].(map[string]any)["columns"].([]any)
			wantColumns := 1
			if noticeLink(sourceURL) != "" {
				wantColumns = 2
			}
			if len(columns) != wantColumns {
				t.Fatalf("unexpected source row: %+v", columns)
			}
			for columnIndex, entry := range columns {
				column := entry.(map[string]any)
				if column["weight"] != 1 || column["width"] != "weighted" || column["vertical_align"] != "center" {
					t.Fatalf("source row must be equal-width and vertically centered: %+v", column)
				}
				content := column["elements"].([]any)[0].(map[string]any)
				if columnIndex == 0 && (content["tag"] != "markdown" || content["content"] != "完整摘要（见下方）" || content["url"] != nil || content["value"] != nil) {
					t.Fatalf("Digest entry must be an honest static label: %+v", content)
				}
				if columnIndex == 1 {
					if content["tag"] != "markdown" || content["content"] != "[查看镜像源仓库]($source_registry)" || content["text_align"] != "right" || content["href"].(map[string]map[string]string)["source_registry"]["url"] != noticeLink(sourceURL) {
						t.Fatalf("safe native source text link missing: %+v", content)
					}
				}
			}
		}
		if !found {
			t.Fatal("missing complete Digest note")
		}
	}
	n.Digest = ""
	data, err := json.Marshal(Render(n, "feishu", Options{SourceURLs: map[string]string{n.Source.ID: "https://source.example/projects"}}))
	if err != nil || !bytes.Contains(data, []byte("[查看镜像源仓库]($source_registry)")) || bytes.Contains(data, []byte(`"tag":"button"`)) {
		t.Fatalf("source link must also render without Digest: %s (%v)", data, err)
	}
}

func TestRegistryNamesAndFullTargetImages(t *testing.T) {
	for _, name := range []struct{ id, display string }{
		{"acr", "ACR"}, {"tcr", "TCR"}, {"My Custom ACR", "My Custom ACR"}, {"my-acr", "my-acr"},
	} {
		for _, vendor := range []string{"feishu", "dingtalk"} {
			for _, format := range []string{"native", "text"} {
				n := exampleNotice("succeeded")
				n.Targets[0].Registry.ID = name.id
				n.Targets[1].Image = "west.example:5443/other/app:v3"
				payload := Render(n, vendor, Options{Format: format})
				data, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				body := string(data)
				for _, expected := range []string{name.display, n.Targets[0].Image, n.Targets[1].Image} {
					if !strings.Contains(body, expected) {
						t.Errorf("%s/%s/%s missing %q: %s", vendor, format, name.id, expected, body)
					}
				}
				if name.id != name.display && strings.Contains(body, "**"+name.id+"**") {
					t.Errorf("unformatted registry name for %s/%s: %s", vendor, format, body)
				}
			}
		}
	}
}

func TestNativeNoticeTagsAndFallbacks(t *testing.T) {
	if elements, body := nativeNotice(model.Notification{}, Options{}); len(elements) != 0 || body != "" {
		t.Fatalf("unexpected empty fields: %+v %q", elements, body)
	}
	for _, test := range []struct{ tag, label string }{
		{"1.2.0", "正式版本"}, {"v1.2.0", "正式版本"},
		{"sync-test-20261202-card", "测试标签"},
		{"latest", "镜像标签"}, {"v2", "镜像标签"}, {"1.2.0-rc.1", "镜像标签"},
	} {
		n := exampleNotice("succeeded")
		n.Image = "source.example/tools/app:" + test.tag
		_, body := nativeNotice(n, Options{})
		if !strings.Contains(body, test.tag+" · "+test.label) {
			t.Errorf("wrong tag classification: %s", body)
		}
	}
	n := exampleNotice("failed")
	n.Targets[0].ErrorCode = "fixture-secret"
	negative := -time.Second
	n.Duration, n.FinishedAt, n.Digest = &negative, nil, ""
	for index := range n.Targets {
		n.Targets[index].Duration, n.Targets[index].Attempts = &negative, 0
	}
	_, body := nativeNotice(n, Options{Language: "en-US", Style: "detailed"})
	for _, hidden := range []string{"fixture-secret", "Retries", "Attempts", "duration", "Duration", "2026-12", "Digest"} {
		if strings.Contains(body, hidden) {
			t.Errorf("exposed unavailable field %q: %s", hidden, body)
		}
	}
	if !strings.Contains(body, "Unknown error (unknown\\_error)") {
		t.Fatalf("missing safe error: %s", body)
	}
	n = exampleNotice("succeeded")
	n.Source.Host, n.Targets[0].Registry.Host = "", ""
	n.Image, n.Targets[0].Image = "tools/app:stable", "team/app:stable"
	_, body = nativeNotice(n, Options{})
	if !strings.Contains(body, "tools/app") || !strings.Contains(body, "team/app:stable") || strings.Contains(body, "source.example") {
		t.Fatalf("incorrect historical result fallback: %s", body)
	}
	for _, timezone := range []string{"", "Local", "Invalid/Timezone"} {
		_, body = nativeNotice(n, Options{Timezone: timezone})
		if !strings.Contains(body, "2026-12-02 03:04:05 (UTC)") {
			t.Errorf("incorrect UTC fallback for %q: %s", timezone, body)
		}
	}
}
