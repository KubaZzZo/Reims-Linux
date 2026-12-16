package main

import (
	"strings"
	"testing"
)

func TestKScreen(t *testing.T) {
	const output = `{"connected":true,"enabled":true,"id":63,"rotation":1,"currentModeId":"65","modes":[{"id":"65","size":{"width":1280,"height":768}},{"id":"77","size":{"width":1280,"height":800}}]}`
	parse := func(text string) (selection, error) {
		return chooseKScreen([]byte(`{"outputs":[`+text+`]}`), 1280, 800)
	}
	s, err := parse(output)
	if err != nil || s != (selection{"63", "1280x800", "1280x768", "77"}) {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"", output + "," + output, strings.Replace(output, "77", "a.disable", 1), strings.Replace(output, "65", "0", 1), strings.Replace(output, "rotation\":1", "rotation\":2", 1)} {
		if _, err := parse(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
