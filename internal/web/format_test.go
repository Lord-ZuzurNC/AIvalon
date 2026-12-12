package web

import (
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestStripLeadingLabel(t *testing.T) {
	labels := []string{"Merlin", "Merlinette", "Gorak"}
	cases := []struct{ name, content, want string }{
		{"plain self-echo", "Merlin: *He closes the book.*", "*He closes the book.*"},
		{"scene-break noise before the echo", "\n\n***\n\nGorak: *He shifts his weight.*", "*He shifts his weight.*"},
		{"case-insensitive", "merlin: hello", "hello"},
		{"no echo, left untouched", "*He waves.* \"Hello.\"", "*He waves.* \"Hello.\""},
		{"name not in the list isn't stripped", "Someone: hi", "Someone: hi"},
		{
			"any matching label is stripped, not just the first one",
			`Merlinette: *She steps forward.*`,
			`*She steps forward.*`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := stripLeadingLabel(c.content, labels); got != c.want {
				t.Errorf("stripLeadingLabel(%q, ...) = %q, want %q", c.content, got, c.want)
			}
		})
	}
}

func TestFormatMessageContent(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{
			"plain text",
			"hello world",
			"hello world",
		},
		{
			"action stripped of asterisks",
			"*waves*",
			`<span class="action">waves</span>`,
		},
		{
			"fully quoted dialogue retains its quotes",
			`"hello there"`,
			`<strong class="dialogue">&#34;hello there&#34;</strong>`,
		},
		{
			"fully quoted sentence",
			`"A wise strategy! I shall stand as the shield."`,
			`<strong class="dialogue">&#34;A wise strategy! I shall stand as the shield.&#34;</strong>`,
		},
		{
			"a genuinely nested quote inside otherwise unquoted narration stays bold",
			`He said "hello" and walked away.`,
			`He said <strong class="dialogue">&#34;hello&#34;</strong> and walked away.`,
		},
		{
			"mixed action and quoted dialogue",
			`*leans back* "I am Merlin." *smiles*`,
			`<span class="action">leans back</span> <strong class="dialogue">&#34;I am Merlin.&#34;</strong> <span class="action">smiles</span>`,
		},
		{
			"curly quotes and guillemets",
			`“Hello.” « Bonjour. »`,
			`<strong class="dialogue">“Hello.”</strong> <strong class="dialogue">« Bonjour. »</strong>`,
		},
		{
			"escapes HTML and never lets a raw tag through",
			`*<script>alert(1)</script>*`,
			`<span class="action">&lt;script&gt;alert(1)&lt;/script&gt;</span>`,
		},
		{
			"unbalanced asterisk degrades gracefully to end of string",
			"*trailing action with no closer",
			`<span class="action">trailing action with no closer</span>`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := formatMessageContent(t.Context(), c.in)
			if got != c.want {
				t.Errorf("formatMessageContent(%q)\n got:  %s\n want: %s", c.in, got, c.want)
			}
			if strings.Contains(got, "<script>") {
				t.Fatal("raw <script> leaked through unescaped")
			}
		})
	}
}

func TestFormatMessageContentBoldsVoiceLabels(t *testing.T) {
	got := formatMessageContent(t.Context(), "*The jetty creaks.*\nVeyra: \"Mind the step.\"\nMaelis Dunross-Thornquill: *bows.* \"Welcome.\"\nShe said it twice: \"no\".\nNote: plain text\nOld Tam the innkeeper: \"Closing.\"")
	for _, want := range []string{
		`<br><strong class="message-voice">Veyra:</strong> <strong class="dialogue">`,
		`<br><strong class="message-voice">Maelis Dunross-Thornquill:</strong> <span class="action">`,
		`<br>She said it twice: <strong class="dialogue">`,
		`<br>Note: plain text`,
		`<strong class="message-voice">Old Tam the innkeeper:</strong>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestFormatFrenchVoiceLabel(t *testing.T) {
	ctx := i18n.WithLang(t.Context(), "fr")
	got := formatMessageContent(ctx, `Veyra: "Bonjour."`)
	if !strings.HasPrefix(got, "<strong class=\"message-voice\">Veyra\u202f:</strong> ") {
		t.Errorf("missing French voice label spacing: %s", got)
	}
}
