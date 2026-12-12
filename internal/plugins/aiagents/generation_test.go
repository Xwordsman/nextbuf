package aiagents

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGenerateRechecksDraft(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) != 2 {
			t.Error("expected system and user messages")
			return
		}
		input := payload.Messages[1].Content
		if strings.Contains(input, "local-only") || !strings.Contains(input, "服务启动失败") {
			t.Error("only public excerpts should be sent")
		}
		body := "感谢分享！"
		if calls.Add(1) == 2 {
			if !strings.Contains(input, "Correction") {
				t.Error("missing rewrite instructions")
			}
			body = "检查容器日志中的第一条报错。"
		}
		answer, _ := json.Marshal(Draft{Body: body, Reason: "主题首帖"})
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":30,"completion_tokens":8}}`, answer)
	}))
	defer server.Close()
	model := ModelConnection{address: server.URL, name: "test"}
	account := Account{Specialties: []string{"Docker"}, ReplyLimit: 60}
	job := Job{TopicID: 1, Kind: "warm"}
	discussion := Discussion{
		Title: "Docker 怎么排查？", Target: 1, Posts: []Post{{Position: 1, Body: "服务启动失败"}},
		TriggerBody: "local-only full text", Recent: []string{"local-only recent reply"},
	}
	result, err := model.Generate(t.Context(), account, job, discussion)
	if err != nil || result.Skip || result.Body != "检查容器日志中的第一条报错。" || calls.Load() != 2 ||
		result.Report.InputTokens != 60 || result.Report.OutputTokens != 16 || !strings.Contains(result.Report.Selection, "Docker") {
		t.Fatalf("rewrite: %+v, %v", result, err)
	}
	result, err = model.Generate(t.Context(), account, job, discussion)
	if err != nil || !result.Skip || result.Body != "" || calls.Load() != 4 {
		t.Fatalf("second failure must skip: %+v, %v", result, err)
	}
	discussion.Tags = []string{"AFF"}
	result, err = model.Generate(t.Context(), account, job, discussion)
	if err != nil || !result.Skip || calls.Load() != 4 {
		t.Fatalf("promotion must skip before model request: %+v, %v", result, err)
	}
}

func TestReplyValidationAndSnapshot(t *testing.T) {
	d := Discussion{Title: "如何调整端口？", Target: 1, TriggerBody: "谢谢", Posts: []Post{{Position: 1, Body: "谢谢"}}}
	snapshot := d.Fingerprint()
	job := Job{TopicID: 1, Body: "修改配置中的监听端口后重启服务。"}
	account := Account{ReplyLimit: 120}
	if err := ValidateReply(job, account, d); err != nil {
		t.Fatal(err)
	}
	d.Recent = []string{"修改配置中的监听端口后重启服务！"}
	if snapshot != d.Fingerprint() || ValidateReply(job, account, d) == nil {
		t.Error("unrelated replies are checked separately from the discussion snapshot")
	}
	d.digests = []string{"edited outside the excerpt"}
	if snapshot == d.Fingerprint() {
		t.Error("edits to the full public body must invalidate approval")
	}
	for _, body := range []string{"老哥，先收藏了", "亲测运行正常", "请访问 https://example.org", "@another", strings.Repeat("测", 121)} {
		job.Body = body
		if ValidateReply(job, account, d) == nil {
			t.Errorf("unexpectedly accepted %q", body)
		}
	}
}
