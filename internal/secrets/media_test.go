package secrets

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStripMediaKeepsTextAndLines(t *testing.T) {
	payload := strings.Repeat("iVBORw0KGgoAAAANSUhEUgAA", 40)
	token := "xoxb-3336494366" + "76-7992618528" + "69-clFJVVIaoJahpORboa3Ba2al"
	cases := map[string]string{
		"claude image": `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + payload + `"}},{"type":"text","text":"` + token + `"}`,
		"pi image":     `{"type":"image","data":"` + payload + `","mimeType":"image/png"}` + "\n" + token,
		"data uri":     `{"type":"input_image","image_url":"data:image/png;base64,` + payload + `"}` + "\n" + token,
	}
	for name, in := range cases {
		out := stripMedia(in)
		if strings.Contains(out, payload[:64]) {
			t.Errorf("%s: payload kept", name)
		}
		if !strings.Contains(out, token) {
			t.Errorf("%s: text next to the image was dropped", name)
		}
		if strings.Count(out, "\n") != strings.Count(in, "\n") {
			t.Errorf("%s: line count moved", name)
		}
	}
	short := `{"data":"c2hvcnQ="}`
	if stripMedia(short) != short {
		t.Error("a short data value is not media and must stay")
	}
}

func TestMessageTextReadsEveryStringOnce(t *testing.T) {
	token := "xoxb-3336494366" + "76-7992618528" + "69-clFJVVIaoJahpORboa3Ba2al"
	longResult := strings.Repeat("log line\n", 100) + "SLACK_TOKEN=" + token
	content := `{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"t1","content":` + jsonString(longResult) + `},` +
		`{"type":"thinking","thinking":"plan","signature":"` + strings.Repeat("Eu8B", 100) + `"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + strings.Repeat("iVBORw0K", 64) + `"}}]}`
	got := messageText(content, "plan")
	if !strings.Contains(got, "\nSLACK_TOKEN="+token) {
		t.Error("a secret deep in a tool result, on its own line, is not in the scanned text")
	}
	for _, gone := range []string{"Eu8BEu8B", "iVBORw0K", `\n`} {
		if strings.Contains(got, gone) {
			t.Errorf("scanned text still holds %q", gone)
		}
	}
	if strings.Count(got, "plan") != 1 {
		t.Error("extracted text already in the JSON was scanned twice")
	}
	if messageText("not json "+token, "") != "not json "+token {
		t.Error("content that is not JSON must be scanned as stored")
	}
	if got := messageText("12345 "+token, ""); !strings.Contains(got, token) {
		t.Errorf("leading JSON token dropped trailing plaintext secret: %q", got)
	}
	multi := `{"content":[{"type":"text","text":"first line\nsecond line"},{"type":"text","text":"third line"}]}`
	multiOut := messageText(multi, "first line\nsecond line\nthird line")
	if strings.Count(multiOut, "third line") != 1 {
		t.Errorf("multi-block extracted text was scanned twice: %q", multiOut)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
