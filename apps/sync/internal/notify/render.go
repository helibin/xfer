package notify

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"registry-sync/internal/model"
)

type Options struct {
	Style, Format, Language, Timezone string
	SourceURLs, TargetURLs            map[string]string
}

type localized struct{ zh, en string }

func (v localized) text(o Options) string {
	if o.Language == "en-US" {
		return v.en
	}
	return v.zh
}

func registryName(registry model.NoticeRegistry) string {
	switch registry.ID {
	case "acr":
		return "ACR"
	case "tcr":
		return "TCR"
	case "":
		return registry.Host
	default:
		return registry.ID
	}
}

var noticeErrors = map[string]localized{
	"registry_endpoint_blocked":      {"仓库访问端点被安全策略拦截", "Registry endpoint blocked by the security policy"},
	"registry_unauthorized":          {"仓库认证失败，请检查凭据", "Registry authentication failed. Check the credentials"},
	"registry_forbidden":             {"仓库访问被拒绝，请检查读写权限", "Registry access denied. Check read and write permissions"},
	"registry_unavailable":           {"仓库暂不可用或网络连接失败", "Registry unavailable or network connection failed"},
	"registry_rate_limit":            {"仓库请求受到限流", "Registry request was rate limited"},
	"registry_insufficient_storage":  {"仓库存储空间或配额不足", "Registry storage or quota exhausted"},
	"registry_payload_too_large":     {"镜像内容超过仓库请求大小限制", "Image content exceeds the registry request size limit"},
	"registry_rejected_request":      {"仓库拒绝了同步请求", "Registry rejected the sync request"},
	"timeout":                        {"同步请求超时", "Sync request timed out"},
	"not_found":                      {"镜像或所需内容不存在", "Image or required content was not found"},
	"source_missing":                 {"源镜像已不存在", "Source image no longer exists"},
	"invalid_registry_data":          {"仓库返回的镜像数据无效或不受支持", "Registry returned invalid or unsupported image data"},
	"unsupported_external_layer":     {"镜像包含不支持的外部层", "Image contains an unsupported external layer"},
	"digest_mismatch":                {"镜像摘要校验不一致", "Image digest verification failed"},
	"storage_unavailable":            {"本地任务数据库暂不可用", "Local task database is unavailable"},
	"destination_ownership_conflict": {"目标镜像存在同步归属冲突", "Target image has a sync ownership conflict"},
	"policy_invalid":                 {"同步策略无效", "Invalid sync policy"},
	"publish_result_unknown":         {"发布结果尚未确认", "Publish result has not been confirmed"},
	"image_content_missing":          {"镜像清单或层内容不完整", "Image manifest or layer content is incomplete"},
	"publish_verification_failed":    {"发布后的镜像校验失败", "Image verification after publishing failed"},
	"unknown_error":                  {"未知错误", "Unknown error"},
}

func SafeErrorCode(code string) string {
	if _, ok := noticeErrors[code]; ok {
		return code
	}
	return "unknown_error"
}

var titles = map[string]localized{
	"succeeded":      {"镜像同步成功", "Image sync succeeded"},
	"partial_failed": {"镜像同步部分失败", "Image sync partially failed"},
	"failed":         {"镜像同步失败", "Image sync failed"},
	"conflict":       {"镜像同步冲突", "Image sync conflict"},
	"recovered":      {"镜像同步已恢复", "Image sync recovered"},
}

var targetStates = map[string]localized{
	"succeeded": {"成功", "Succeeded"},
	"skipped":   {"已一致（跳过）", "Already in sync (skipped)"},
	"failed":    {"失败", "Failed"},
	"conflict":  {"冲突", "Conflict"},
}

func noticeTitle(n model.Notification, o Options) string {
	if n.State == "recovered" && n.RecoveredChanged {
		return localized{"新版本已恢复同步", "Sync recovered with a new version"}.text(o)
	}
	if title, ok := titles[n.State]; ok {
		return title.text(o)
	}
	return localized{"镜像同步结果", "Image sync result"}.text(o)
}

var noticeMarkdown = strings.NewReplacer(
	"\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "~", "\\~", "[", "\\[", "]", "\\]",
	"(", "\\(", ")", "\\)", "!", "\\!", "|", "\\|", "#", "\\#", "@", "\\@",
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "\n", " ", "\r", " ", "\u2028", " ", "\u2029", " ",
)

func RenderText(n model.Notification, o Options) string {
	return noticeTitle(n, o) + "\n" + noticeBody(n, o, false)
}

func noticeBody(n model.Notification, o Options, markdown bool) string {
	value := func(s string) string {
		if markdown {
			return noticeMarkdown.Replace(s)
		}
		return s
	}
	label := func(zh, en, content string) string {
		return localized{zh + "：", en + ": "}.text(o) + content
	}
	registry := func(r model.NoticeRegistry) string {
		if r.ID == "" {
			return value(r.Host)
		}
		if r.Host == "" {
			return value(registryName(r))
		}
		return value(registryName(r)) + " (" + value(r.Host) + ")"
	}
	compact := o.Style == "compact"
	separator := "\n\n"
	if compact {
		separator = "\n"
	}
	success := 0
	for _, t := range n.Targets {
		if t.State == "succeeded" || t.State == "skipped" {
			success++
		}
	}
	var main []string
	if n.Image != "" {
		main = append(main, label("镜像", "Image", value(n.Image)))
	}
	if n.Source.ID != "" || n.Source.Host != "" {
		main = append(main, label("来源", "Source", registry(n.Source)))
	}
	if len(n.Targets) > 0 {
		main = append(main, label("成功/总数", "Succeeded/Total", fmt.Sprintf("%d/%d", success, len(n.Targets))))
	}
	if n.Duration != nil && *n.Duration >= 0 {
		main = append(main, label("总耗时", "Total duration", n.Duration.String()))
	}
	if len(n.RecoveredBatches) > 0 {
		batches := make([]string, 0, len(n.RecoveredBatches))
		for _, id := range n.RecoveredBatches {
			batches = append(batches, strconv.FormatInt(id, 10))
		}
		zh, en := "已恢复此前失败批次", "Recovered previous failed batches"
		if n.RecoveredChanged {
			zh, en = "关联失败批次", "Related failed batches"
		}
		main = append(main, label(zh, en, strings.Join(batches, ", ")))
	}
	groups := []string{strings.Join(main, "\n")}
	if len(n.Targets) != 0 {
		lines := []string{localized{"目标", "Targets"}.text(o)}
		for _, t := range n.Targets {
			state, ok := targetStates[t.State]
			if !ok {
				state = localized{"状态未知", "Unknown status"}
			}
			line := "• " + registry(t.Registry) + " · " + value(t.Image) + " · " + state.text(o)
			if t.Duration != nil && *t.Duration >= 0 {
				line += " · " + label("耗时", "Duration", t.Duration.String())
			}
			if t.State == "failed" || t.State == "conflict" {
				code := SafeErrorCode(t.ErrorCode)
				line += " · " + noticeErrors[code].text(o) + " (" + value(code) + ")"
				if t.Attempts > 0 {
					line += " · " + label("重试", "Retries", strconv.Itoa(t.Attempts-1))
				}
			}
			if o.Style == "detailed" && t.Attempts > 0 {
				line += " · " + label("尝试", "Attempts", strconv.Itoa(t.Attempts))
			}
			lines = append(lines, line)
		}
		groups = append(groups, strings.Join(lines, "\n"))
	}
	var footer []string
	if n.BatchID > 0 {
		footer = append(footer, label("批次", "Batch", "#"+strconv.FormatInt(n.BatchID, 10)))
	}
	if n.Digest != "" {
		groups = append(groups, "Digest\n"+value(shortDigest(n.Digest))+"\n"+localized{"完整摘要", "Full digest"}.text(o)+"\n"+value(n.Digest))
	}
	if n.FinishedAt != nil && !n.FinishedAt.IsZero() {
		loc := time.UTC
		if o.Timezone != "" && o.Timezone != "Local" {
			if loaded, err := time.LoadLocation(o.Timezone); err == nil {
				loc = loaded
			}
		}
		footer = append(footer, label("完成时间", "Finished at", n.FinishedAt.In(loc).Format(time.RFC3339)))
	}
	if compact {
		groups = append(groups, strings.Join(footer, " · "))
	} else {
		groups = append(groups, strings.Join(footer, "\n"))
	}
	return strings.Join(groups, separator)
}

// Render builds the vendor payload before signing.
func Render(n model.Notification, vendor string, o Options) map[string]any {
	if vendor == "feishu" {
		if o.Format == "text" {
			return map[string]any{"msg_type": "text", "content": map[string]string{"text": RenderText(n, o)}}
		}
		color := "blue"
		switch n.State {
		case "succeeded", "recovered":
			color = "green"
		case "partial_failed", "conflict":
			color = "orange"
		case "failed":
			color = "red"
		}
		elements, _ := nativeNotice(n, o)
		actions := noticeActions(n, o)
		var columns []any
		if n.Digest != "" {
			columns = append(columns, map[string]any{"tag": "column", "width": "weighted", "weight": 1, "vertical_align": "center", "elements": []any{
				map[string]any{"tag": "markdown", "content": localized{"完整摘要（见下方）", "Full digest (below)"}.text(o), "text_align": "left"}}})
		}
		if n.Source.ID != "" && n.Source.Host != "" && len(actions) > 0 && actions[0].(map[string]any)["url"] == noticeLink(o.SourceURLs[n.Source.ID]) {
			source := actions[0].(map[string]any)
			label := source["text"].(map[string]string)["content"]
			columns = append(columns, map[string]any{"tag": "column", "width": "weighted", "weight": 1, "vertical_align": "center", "elements": []any{
				map[string]any{"tag": "markdown", "content": "[" + label + "]($source_registry)", "text_align": "right", "href": map[string]map[string]string{"source_registry": {"url": source["url"].(string)}}}}})
			actions = actions[1:]
		}
		if len(columns) > 0 {
			elements = append(elements, map[string]any{"tag": "column_set", "flex_mode": "none", "columns": columns})
		}
		if n.Digest != "" {
			elements = append(elements, map[string]any{"tag": "note", "elements": []any{map[string]string{"tag": "plain_text", "content": n.Digest}}})
		}
		for len(actions) != 0 {
			count := min(5, len(actions))
			elements = append(elements, map[string]any{"tag": "action", "actions": actions[:count]})
			actions = actions[count:]
		}
		return map[string]any{"msg_type": "interactive", "card": map[string]any{
			"config":   map[string]any{"wide_screen_mode": true},
			"header":   map[string]any{"template": color, "title": map[string]string{"tag": "plain_text", "content": nativeTitle(n, o)}},
			"elements": elements,
		}}
	}
	if vendor == "dingtalk" {
		if o.Format == "text" {
			return map[string]any{"msgtype": "text", "text": map[string]string{"content": RenderText(n, o)}}
		}
		title := nativeTitle(n, o)
		_, body := nativeNotice(n, o)
		text := "### " + title + "\n\n" + strings.ReplaceAll(body, "\n", "  \n")
		return map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": title, "text": text}}
	}
	return nil
}

func nativeTitle(n model.Notification, o Options) string {
	title := noticeTitle(n, o)
	switch n.State {
	case "succeeded", "recovered":
		title = "✅ " + title
	case "partial_failed", "conflict":
		title = "⚠️ " + title
	case "failed":
		title = "❌ " + title
	}
	if len(n.Targets) == 0 {
		return title
	}
	success := 0
	for _, target := range n.Targets {
		if target.State == "succeeded" || target.State == "skipped" {
			success++
		}
	}
	return fmt.Sprintf("%s · %d/%d", title, success, len(n.Targets))
}

func noticeImage(image string, registry model.NoticeRegistry) string {
	if registry.Host != "" {
		return strings.TrimPrefix(image, registry.Host+"/")
	}
	return image
}

func nativeNotice(n model.Notification, o Options) ([]any, string) {
	var elements []any
	var sections []string
	block := func(content string) {
		if content != "" {
			elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": content}})
			sections = append(sections, content)
		}
	}
	row := func(left, right string, leftWeight, rightWeight int) {
		if left == "" || right == "" {
			block(left + right)
			return
		}
		leftColumn := map[string]any{"tag": "column", "width": "weighted", "weight": leftWeight, "vertical_align": "center", "elements": []any{
			map[string]any{"tag": "markdown", "content": left}}}
		if leftWeight == 0 {
			leftColumn["width"] = "auto"
			delete(leftColumn, "weight")
		}
		elements = append(elements, map[string]any{"tag": "column_set", "flex_mode": "none", "background_style": "default", "columns": []any{
			leftColumn,
			map[string]any{"tag": "column", "width": "weighted", "weight": rightWeight, "vertical_align": "center", "elements": []any{
				map[string]any{"tag": "markdown", "content": right, "text_align": "right"}}},
		}})
		sections = append(sections, left+"\n"+right)
	}
	separator := func() {
		if o.Style != "compact" && len(elements) > 0 {
			elements = append(elements, map[string]any{"tag": "hr"})
		}
	}
	value := noticeMarkdown.Replace
	image := noticeImage(n.Image, n.Source)
	if image != "" {
		repository, tag := image, ""
		if index := strings.LastIndex(image, ":"); index > strings.LastIndex(image, "/") && !strings.Contains(image, "@") {
			repository, tag = image[:index], image[index+1:]
		}
		content := "REGISTRY SYNC\n**" + value(repository) + "**"
		if tag != "" {
			kind := localized{"镜像标签", "Image tag"}.text(o)
			if strings.HasPrefix(strings.ToLower(tag), "sync-test-") {
				kind = localized{"测试标签", "Test tag"}.text(o)
			} else if noticeReleaseTag.MatchString(tag) {
				kind = localized{"正式版本", "Release version"}.text(o)
			}
			content += "\n" + value(tag) + " · " + kind
		}
		block(content)
	}
	source := value(n.Source.ID)
	if n.Source.Host != "" {
		if source != "" {
			source += "\n"
		}
		source += value(n.Source.Host)
	}
	if source != "" {
		source = localized{"源仓库", "Source registry"}.text(o) + "\n" + source
	}
	duration := ""
	if n.Duration != nil && *n.Duration >= 0 {
		duration = localized{"总耗时", "Total duration"}.text(o) + "\n**" + n.Duration.String() + "**"
	}
	row(source, duration, 1, 1)
	if len(n.Targets) > 0 {
		separator()
		block("**" + localized{"同步结果", "Sync results"}.text(o) + "**")
	}
	for _, target := range n.Targets {
		state, ok := targetStates[target.State]
		if !ok {
			state = localized{"状态未知", "Unknown status"}
		}
		icon := "❔"
		switch target.State {
		case "succeeded", "skipped":
			icon = "✅"
		case "failed":
			icon = "❌"
		case "conflict":
			icon = "⚠️"
		}
		name := registryName(target.Registry)
		content := icon + " **" + value(name) + "** · " + state.text(o)
		if target.Image != "" {
			content += "\n" + value(target.Image)
		}
		if target.State == "failed" || target.State == "conflict" {
			code := SafeErrorCode(target.ErrorCode)
			content += "\n" + noticeErrors[code].text(o) + " (" + value(code) + ")"
			if target.Attempts > 0 {
				content += " · " + localized{"重试：", "Retries: "}.text(o) + strconv.Itoa(target.Attempts-1)
			}
		}
		if o.Style == "detailed" && target.Attempts > 0 {
			content += "\n" + localized{"尝试：", "Attempts: "}.text(o) + strconv.Itoa(target.Attempts)
		}
		elapsed := ""
		if target.Duration != nil && *target.Duration >= 0 {
			elapsed = target.Duration.String()
		}
		row(content, elapsed, 4, 1)
	}
	if len(n.RecoveredBatches) > 0 {
		batches := make([]string, 0, len(n.RecoveredBatches))
		for _, id := range n.RecoveredBatches {
			batches = append(batches, strconv.FormatInt(id, 10))
		}
		label := localized{"已恢复此前失败批次：", "Recovered previous failed batches: "}
		if n.RecoveredChanged {
			label = localized{"关联失败批次：", "Related failed batches: "}
		}
		block(label.text(o) + strings.Join(batches, ", "))
	}
	if n.Digest != "" || n.BatchID > 0 || (n.FinishedAt != nil && !n.FinishedAt.IsZero()) {
		separator()
	}
	if n.Digest != "" {
		row("Digest", value(shortDigest(n.Digest)), 0, 1)
	}
	batch := ""
	if n.BatchID > 0 {
		batch = localized{"同步批次 #", "Batch #"}.text(o) + strconv.FormatInt(n.BatchID, 10)
	}
	finished := ""
	if n.FinishedAt != nil && !n.FinishedAt.IsZero() {
		loc := time.UTC
		if o.Timezone != "" && o.Timezone != "Local" {
			if loaded, err := time.LoadLocation(o.Timezone); err == nil {
				loc = loaded
			}
		}
		finished = n.FinishedAt.In(loc).Format("2006-01-02 15:04:05") + " (" + loc.String() + ")"
	}
	row(batch, finished, 1, 2)
	if n.Digest != "" {
		sections = append(sections, localized{"完整摘要", "Full digest"}.text(o)+"\n"+value(n.Digest))
	}
	separatorText := "\n\n"
	if o.Style == "compact" {
		separatorText = "\n"
	}
	return elements, strings.Join(sections, separatorText)
}

var noticeReleaseTag = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
var noticeSHA256 = regexp.MustCompile(`^sha256:[a-fA-F0-9]{64}$`)

func shortDigest(digest string) string {
	if noticeSHA256.MatchString(digest) {
		return digest[:13] + "…" + digest[len(digest)-6:]
	}
	return digest
}

var noticeHostname = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func noticeLink(raw string) string {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\t\\") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return ""
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if port := u.Port(); port != "" {
		if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
			return ""
		}
	}
	if strings.HasSuffix(u.Host, ":") || strings.HasPrefix(u.Host, "[") != strings.Contains(host, ":") {
		return ""
	}
	if net.ParseIP(host) == nil && (len(host) > 253 || !noticeHostname.MatchString(host)) {
		return ""
	}
	for _, segment := range strings.Split(strings.ToLower(u.Path), "/") {
		if segment == "bot" || segment == "robot" || segment == "webhook" || segment == "webhooks" {
			return ""
		}
	}
	return u.String()
}

func noticeActions(n model.Notification, o Options) []any {
	var actions []any
	seen := map[string]bool{}
	add := func(id, raw, label string) {
		link := noticeLink(raw)
		if id == "" || link == "" || seen[link] {
			return
		}
		seen[link] = true
		actions = append(actions, map[string]any{
			"tag": "button", "type": "default", "url": link,
			"text": map[string]string{"tag": "plain_text", "content": label},
		})
	}
	if n.Source.Host != "" {
		add(n.Source.ID, o.SourceURLs[n.Source.ID], localized{"查看镜像源仓库", "View source registry"}.text(o))
	}
	for _, t := range n.Targets {
		if t.Registry.Host != "" {
			add(t.Registry.ID, o.TargetURLs[t.Registry.ID], localized{"目标：", "Target: "}.text(o)+registryName(t.Registry))
		}
	}
	return actions
}
