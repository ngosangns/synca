package core

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// canary is the secret every masking fuzz plants. It has no characters that any
// shape treats as a separator.
const canary = "Zq9CANARY7xy"

// FuzzSecretsNeverSurviveMasking plants the canary in every position synca
// treats as secret, with arbitrary text around it.
func FuzzSecretsNeverSurviveMasking(f *testing.F) {
	for _, s := range []string{"", "run", "https://h/p", "x y", "a=b", `"q"`, "--u=", "@"} {
		f.Add(s, s, uint8(0))
	}
	f.Fuzz(func(t *testing.T, before, after string, shape uint8) {
		if strings.Contains(before+after, canary) {
			t.Skip()
		}
		// The surroundings are separate shell words: they cannot turn the
		// secret shape into something else.
		clean := func(s string) string {
			return strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) || strings.ContainsRune(`"'=:/?&@#`, r) || !unicode.IsPrint(r) {
					return -1
				}
				return r
			}, s)
		}
		b, a := clean(before), clean(after)
		shapes := []string{
			b + " API_KEY=" + canary + " " + a,
			b + ` TOKEN="` + canary + `" ` + a,
			b + " --password='" + canary + "' " + a,
			b + " -H 'X-Api-Key: " + canary + "' " + a,
			b + ` -H "Authorization: Bearer ` + canary + `"`,
			"https://h/" + b + "?api_key=" + canary + "&x=" + a,
			"https://h/p?x=" + b + "&token=" + canary,
			"https://u:" + b + canary + "@h/" + a,
			"https://u:" + b + "@" + canary + "@h/" + a,
			"--url=https://h/?secret=" + canary,
			"--header=Authorization: " + canary,
		}
		in := shapes[int(shape)%len(shapes)]
		if out := maskSecretsInString(in); strings.Contains(out, canary) {
			t.Fatalf("leaked %q -> %q", in, out)
		}
		if !secretInCommand(in) {
			t.Fatalf("accepted into a hook command: %q", in)
		}
		u := "https://h/?api_key=" + canary
		n := &McpNormalized{
			Command: []string{in}, Args: []string{"--token", canary, in}, URL: &u,
			Env: map[string]string{b: canary}, Headers: map[string]string{a: canary},
		}
		shown, _ := json.Marshal(MaskNormalized(n))
		if bytes.Contains(shown, []byte(canary)) {
			t.Fatalf("leaked from a server definition: %s", shown)
		}
	})
}

// FuzzSettingsSplice edits the hooks of an arbitrary settings file: the result
// must be valid JSON with every other member byte-identical.
func FuzzSettingsSplice(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":1}`, "{\n  \"a\" : \"<&>\",\n  \"hooks\": {\"Stop\": []}\n}\n", `{"hooks":{},"z":12345678901234567}`, `{"hooks":{"X":[{"a":1}]},"hooks":{}}`, `[]`, `null`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		sh, err := readSharedHooks(data)
		if err != nil {
			return
		}
		doc := sh.doc
		doc.events = append(doc.events, &hooksEvent{name: "SyncaProbe", items: [][]byte{[]byte(`{"hooks":[]}`)}})
		out, err := sh.spliceHooks(doc)
		if err != nil {
			return
		}
		if !json.Valid(out) {
			t.Fatalf("invalid output from %q: %q", data, out)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return
		}
		members := func(b []byte) []string {
			ms, err := topLevelMembers(b)
			if err != nil {
				t.Fatalf("cannot reread %q: %v", b, err)
			}
			var got []string
			for _, m := range ms {
				if m.key != "hooks" {
					got = append(got, m.key+"\x00"+string(b[m.start:m.end]))
				}
			}
			return got
		}
		if was, is := members(data), members(out); strings.Join(was, "\x01") != strings.Join(is, "\x01") {
			t.Fatalf("other members changed: %q -> %q", data, out)
		}
	})
}

// FuzzParseHooksFile: a hub either fails or holds only valid hooks.
func FuzzParseHooksFile(f *testing.F) {
	f.Add([]byte(`{"version":1,"hooks":{"a":{"event":"Stop","handler":{"command":"x"}}}}`))
	f.Add([]byte(`{"version":2}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		hf, err := ParseHooksFile(data)
		if err != nil {
			return
		}
		for id, h := range hf.Hooks {
			if err := ValidateHook(id, h); err != nil || !safeName(id) {
				t.Fatalf("parsed an invalid hook %q: %v", id, err)
			}
		}
	})
}

// FuzzSkillKeyStaysInside: whatever a SKILL.md claims as its name, the key
// used to build paths is one folder name.
func FuzzSkillKeyStaysInside(f *testing.F) {
	for _, s := range []string{"a", "..", "../../x", "a/b", ".synca-stage", " . ", `..\..`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		dir := filepath.Join(t.TempDir(), "folder")
		mustWrite(t, filepath.Join(dir, "SKILL.md"), "---\nname: "+name+"\n---\n")
		key := NormalizeKey(SkillDisplayName(dir))
		if !safeName(key) {
			t.Fatalf("name %q gave key %q", name, key)
		}
	})
}
