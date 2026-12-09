package main

// Live probe: drive the agentloop AND a raw SSE read against a real
// endpoint, logging every event with a timestamp. Diagnostic tooling for
// zombie-stream stalls (bytes alive, content dead): the cross-client
// evidence that the ~180s stream kill lives in the router came from here.
import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

func stamp() string { return time.Now().Format("15:04:05.000") }

func main() {
	mode := "loop"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	key := os.Getenv("SCOUT_9ROUTER_KEY")
	// endpoint and model come from the environment: a diagnostic must not
	// hardcode infrastructure addresses (gitleaks rfc1918 rule).
	endpoint := os.Getenv("PROBE_ENDPOINT")
	if endpoint == "" {
		fmt.Fprintln(os.Stderr, "probe: set PROBE_ENDPOINT (e.g. http://host:port/v1)")
		os.Exit(2)
	}
	model := "netmind/zai-org/GLM-5.3-Flash"
	doc, _ := os.ReadFile(`E:\nt170\VSKILL\vAiPlatform\vanguard-spec\.vanguard\docs\design\vanguard.md`)
	prompt := string(doc) + "\n\nPhan tich tai lieu tren tung phan mot, chi tiet."
	fmt.Printf("[%s] probe mode=%s prompt=%d chars\n", stamp(), mode, len(prompt))

	if mode == "raw" {
		rawSSE(endpoint, key, model, prompt)
		return
	}

	stream := agentloop.NewOpenAICompatStreamer(endpoint, key, model)
	stream.Timeout = 20 * time.Second // short semantic watchdog: reap fast, see it live
	store := agentloop.NewMemorySessionStore()
	cfg := agentloop.DefaultAgentConfig()
	cfg.Model = model
	cfg.Retry.Mode = agentloop.RetryNormal
	cfg.Retry.MaxRetries = 1
	cfg.Retry.InitialDelay = time.Millisecond
	cfg.Retry.MaxDelay = time.Millisecond
	agent := agentloop.NewReactLoopAgent(cfg, stream, store)
	lastThink, lastText := 0, 0
	res, err := agent.RunTurn(context.Background(), agentloop.TurnInput{
		SessionID: "probe-zombie",
		Prompt:    prompt,
		MaxTokens: 32768,
		OnEvent: func(ev agentloop.LoopEvent) {
			switch ev.Kind {
			case agentloop.LoopEventThinkingDelta:
				lastThink += len(ev.Delta)
			case agentloop.LoopEventTextDelta:
				lastText += len(ev.Delta)
			default:
				return
			}
			fmt.Printf("[%s] delta think=%d text=%d\n", stamp(), lastThink, lastText)
		},
	})
	if err != nil {
		fmt.Printf("[%s] ERR %v\n", stamp(), err)
	}
	if res != nil {
		fmt.Printf("[%s] DONE finish=%s answer=%d chars think=%d chars usage in=%d out=%d cache=%d\n",
			stamp(), res.FinishReason, len(res.Answer), len(res.Thinking),
			res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.CacheReadTokens)
	}
}

func rawSSE(endpoint, key, model, prompt string) {
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}],"stream":true,"max_tokens":32768}`, model, prompt)
	req, _ := http.NewRequest("POST", endpoint+"/chat/completions", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 60 * time.Second}}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("[%s] raw ERR %v\n", stamp(), err)
		return
	}
	// Drain-only close on a diagnostic read path: nothing to act on.
	defer func() { _ = resp.Body.Close() }()
	fmt.Printf("[%s] raw status=%d ct=%s\n", stamp(), resp.StatusCode, resp.Header.Get("Content-Type"))
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lines, content, think := 0, 0, 0
	lastReport := time.Now()
	for sc.Scan() {
		lines++
		line := sc.Text()
		if strings.Contains(line, `"reasoning_content"`) {
			think++
		}
		if strings.Contains(line, `"content":"`) {
			content++
		}
		if time.Since(lastReport) >= 5*time.Second {
			fmt.Printf("[%s] raw alive %s lines=%d thinkChunks=%d contentChunks=%d total=%s\n",
				stamp(), time.Since(start).Round(time.Second), lines, think, content, time.Since(start).Round(time.Second))
			lastReport = time.Now()
		}
	}
	fmt.Printf("[%s] raw END err=%v lines=%d thinkChunks=%d contentChunks=%d dur=%s\n",
		stamp(), sc.Err(), lines, think, content, time.Since(start).Round(time.Second))
}
