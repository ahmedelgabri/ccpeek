package secrets

import (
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
