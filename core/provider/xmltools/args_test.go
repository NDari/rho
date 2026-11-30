package xmltools

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func sch(t *testing.T, js string) *object {
	t.Helper()
	v, err := decodeOrdered([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return asObject(v)
}

// same compares arguments to expected JSON, ignoring key order.
func same(t *testing.T, got any, want string) {
	t.Helper()
	js, err := marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var g, w any
	if err := json.Unmarshal(js, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("got %s\nwant %s", js, want)
	}
}

const (
	bashSchema = `{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"number"}},"required":["command"]}`
	readSchema = `{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["path"]}`
	editSchema = `{"type":"object","properties":{"path":{"type":"string"},"edits":{"type":"array","items":{"type":"object","properties":{"old_text":{"type":"string"},"new_text":{"type":"string"}},"required":["old_text","new_text"]}}},"required":["path","edits"]}`
)

func TestParseArguments(t *testing.T) {
	tests := []struct {
		name, schema, body, decode, want string
	}{
		{"raw strings and numbers", bashSchema, "\n<parameter name=\"command\">\ngrep -n \"a < b && c > d\" *.go | head\necho 'done'\n</parameter>\n<parameter name=\"timeout\">30</parameter>\n", "",
			`{"command":"grep -n \"a < b && c > d\" *.go | head\necho 'done'","timeout":30}`},
		{"numbers trimmed", readSchema, `<parameter name="path">a.go</parameter><parameter name="offset"> 10 </parameter>`, "", `{"path":"a.go","offset":10}`},
		{"item lists keep code raw", editSchema, "\n<parameter name=\"path\">app.go</parameter>\n<parameter name=\"edits\">\n<item>\n<old_text>\nx := \"hello\"\nif a < b {}\n</old_text>\n<new_text>\nx := \"hi \\n there\"\n</new_text>\n</item>\n<item>\n<old_text>foo()</old_text>\n<new_text>bar()</new_text>\n</item>\n</parameter>", "",
			`{"path":"app.go","edits":[{"old_text":"x := \"hello\"\nif a < b {}","new_text":"x := \"hi \\n there\""},{"old_text":"foo()","new_text":"bar()"}]}`},
		{"JSON list", editSchema, `<parameter name="path">a</parameter><parameter name="edits">[{"old_text":"a","new_text":"b"}]</parameter>`, "", `{"path":"a","edits":[{"old_text":"a","new_text":"b"}]}`},
		{"value containing </parameter>", bashSchema, "<parameter name=\"command\">echo \"</parameter>\" > x</parameter>\n<parameter name=\"timeout\">5</parameter>", "", `{"command":"echo \"</parameter>\" > x","timeout":5}`},
		{"CDATA", bashSchema, `<parameter name="command"><![CDATA[echo <hi>]]></parameter>`, "", `{"command":"echo <hi>"}`},
		{"child tags", readSchema, "\n<path>a.go</path>\n<limit>5</limit>\n", "", `{"path":"a.go","limit":5}`},
		{"JSON body", bashSchema, `{"command":"ls"}`, "", `{"command":"ls"}`},
		{"JSON name/arguments body", bashSchema, `{"name":"bash","arguments":{"command":"ls"}}`, "", `{"command":"ls"}`},
		{"inner tool wrapper", editSchema, "\n<tool name=\"edit\">\n<parameter name=\"path\">app.go</parameter>\n<parameter name=\"edits\">\n<item>\n<old_text>hello</old_text>\n<new_text>hi <friend></new_text>\n</item>\n</parameter>\n</tool>\n", "",
			`{"path":"app.go","edits":[{"old_text":"hello","new_text":"hi <friend>"}]}`},
		{"parameter named tool", `{"type":"object","properties":{"tool":{"type":"string"}}}`, "<tool>hammer</tool>", "", `{"tool":"hammer"}`},
		{"entities kept by default", editSchema, `<parameter name="path">a</parameter><parameter name="edits"><item><old_text>&amp;amp;</old_text><new_text>&lt;b&gt;</new_text></item></parameter>`, "", `{"path":"a","edits":[{"old_text":"&amp;amp;","new_text":"&lt;b&gt;"}]}`},
		{"entities always decoded in one pass", editSchema, `<parameter name="path">a</parameter><parameter name="edits"><item><old_text>&amp;amp;</old_text><new_text>hi &lt;friend&gt; &amp; &quot;co&quot; &apos;x&apos;</new_text></item></parameter>`, DecodeAlways,
			`{"path":"a","edits":[{"old_text":"&amp;","new_text":"hi <friend> & \"co\" 'x'"}]}`},
		{"CDATA never decoded", bashSchema, `<parameter name="command"><![CDATA[echo &amp;]]></parameter>`, DecodeAlways, `{"command":"echo &amp;"}`},
		{"auto leaves raw markup alone", editSchema, `<parameter name="path">a</parameter><parameter name="edits"><item><old_text><p>Tom &amp; Jerry</p></old_text><new_text>hi &lt;friend&gt; &amp; "co"</new_text></item></parameter>`, DecodeAuto,
			`{"path":"a","edits":[{"old_text":"<p>Tom &amp; Jerry</p>","new_text":"hi <friend> & \"co\""}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args, perr := parseArguments(tc.body, sch(t, tc.schema), false, tc.decode)
			if perr != "" {
				t.Fatalf("error: %s", perr)
			}
			same(t, args, tc.want)
		})
	}
}

func TestParseArgumentsErrorsAndPartial(t *testing.T) {
	if _, perr := parseArguments("please run ls", sch(t, bashSchema), false, ""); perr == "" {
		t.Error("garbage body: no error")
	}
	args, perr := parseArguments(`<parameter name="path">a.go</parameter><parameter name="content">half`, nil, true, "")
	if perr != "" {
		t.Fatal(perr)
	}
	same(t, args, `{"path":"a.go"}`)
}

func TestFindNameInBody(t *testing.T) {
	for body, want := range map[string]string{
		`{"name":"bash","arguments":{}}`:                      "bash",
		`<name>read</name>`:                                   "read",
		"\n<tool name=\"edit\">\n<parameter name=\"path\">a":  "edit",
		"\n<tool_call name=\"read\">\n<parameter name=\"x\">": "read",
	} {
		if got := findNameInBody(body); got != want {
			t.Errorf("findNameInBody(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestShouldDecode(t *testing.T) {
	for _, tc := range []struct {
		v, mode string
		want    bool
	}{
		{`hi &lt;friend&gt; &amp; "co"`, DecodeAuto, true},
		{"hi &amp; &quot;co&quot;", DecodeAuto, true},
		{`<a href="?a=1&amp;b=2">Tom &amp; Jerry</a>`, DecodeAuto, false},
		{"a && b &amp; c", DecodeAuto, false},
		{"no entities here", DecodeAuto, false},
		{"&amp;", DecodeOff, false},
		{"<b>&amp;</b>", DecodeAlways, true},
	} {
		if got := shouldDecode(tc.v, tc.mode); got != tc.want {
			t.Errorf("shouldDecode(%q, %s) = %v", tc.v, tc.mode, got)
		}
	}
}

func TestSerializeRoundTrip(t *testing.T) {
	for _, tc := range []struct{ name, schema, args string }{
		{"bash", bashSchema, `{"command":"cd x && ls\necho \"<done>\"","timeout":3}`},
		{"read", readSchema, `{"path":"a.go","offset":1,"limit":20}`},
		{"edit", editSchema, `{"path":"a.go","edits":[{"old_text":"line1\nline2","new_text":"x"},{"old_text":"y","new_text":"z\n  indented"}]}`},
	} {
		xml := serializeToolCall(tc.name, json.RawMessage(tc.args))
		body := xml[strings.Index(xml, ">")+1 : strings.LastIndex(xml, "</tool_call>")]
		args, perr := parseArguments(body, sch(t, tc.schema), false, "")
		if perr != "" {
			t.Fatalf("%s: %s\n%s", tc.name, perr, xml)
		}
		same(t, args, tc.args)
		// Key order is kept, so replays are stable.
		js, _ := marshal(args)
		if string(js) != tc.args {
			t.Errorf("%s: order changed: %s", tc.name, js)
		}
	}
}

const (
	writeSchema = `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`
	// looseSchema has one parameter per kind of schema the parser reads.
	looseSchema = `{"type":"object","properties":{
		"n":{"type":"integer"},
		"x":{"type":"number"},
		"flag":{"type":"boolean"},
		"maybe":{"type":["integer","null"]},
		"ids":{"anyOf":[{"type":"null"},{"type":"array","items":{"type":"string"}}]},
		"blank":{"enum":[]},
		"mode":{"enum":["fast","slow"]},
		"version":{"enum":["1.0","2.0"]},
		"level":{"enum":[1,2]},
		"on":{"const":true},
		"opts":{"type":["object","null"],"properties":{"a":{"type":"integer"}}},
		"obj":{"type":"object","properties":{"a":{"type":"integer"}}},
		"grid":{"type":"array","items":{"type":"array","items":{"type":"string"}}},
		"paths":{"type":"array","items":{"type":"string"}}
	}}`
)

func TestParseArgumentsFallbacks(t *testing.T) {
	p := func(name, value string) string { return `<parameter name="` + name + `">` + value + `</parameter>` }
	tests := []struct {
		name, schema, body, want string
	}{
		// Parameters the schema does not know: JSON-looking values are
		// parsed, anything else is kept as written.
		{"unknown parameters", bashSchema, p("command", "ls") + p("env", `{"A":"1"}`) + p("retries", "3") + p("note", `"quoted"`) + p("word", "hello"),
			`{"command":"ls","env":{"A":"1"},"retries":3,"note":"\"quoted\"","word":"hello"}`},
		// A value of the wrong type is passed on for the tool to reject.
		{"type mismatch kept", looseSchema, p("n", "many") + p("flag", "yes") + p("x", `"7"`), `{"n":"many","flag":"yes","x":"7"}`},
		{"numbers JSON does not allow", looseSchema, p("x", ".5") + p("n", "+5"), `{"x":0.5,"n":5}`},
		{"booleans", looseSchema, p("flag", " TRUE ") + p("on", "false"), `{"flag":true,"on":false}`},
		{"empty integer is not null", looseSchema, p("n", ""), `{"n":""}`},
		{"nullable", looseSchema, p("maybe", "") + p("maybe", "null"), `{"maybe":[null,null]}`},
		{"nullable with a value", looseSchema, p("maybe", "4"), `{"maybe":4}`},
		{"nullable with a mismatch", looseSchema, p("maybe", "abc"), `{"maybe":"abc"}`},
		{"anyOf list uses its variant's items", looseSchema, p("ids", "<item>1</item><item>2</item>"), `{"ids":["1","2"]}`},
		{"empty enum", looseSchema, p("blank", "x"), `{"blank":"x"}`},
		{"enum of strings", looseSchema, p("mode", "fast") + p("version", "2.0"), `{"mode":"fast","version":"2.0"}`},
		{"enum of numbers", looseSchema, p("level", "2"), `{"level":2}`},
		{"object as null", looseSchema, p("opts", "null"), `{"opts":null}`},
		{"object from child tags", looseSchema, p("obj", "\n<a>5</a>\n"), `{"obj":{"a":5}}`},
		{"object from JSON", looseSchema, p("obj", `{"a":1}`), `{"obj":{"a":1}}`},
		{"nested lists", looseSchema, p("grid", "<item><item>a</item><item>b</item></item><item><item>c</item></item>"), `{"grid":[["a","b"],["c"]]}`},
		{"stray closing item", looseSchema, p("paths", "<item>a</item></item><item>b</item>"), `{"paths":["a","b"]}`},
		{"repeated parameter collects a list", looseSchema, p("paths", "a") + p("paths", "b") + p("paths", "c") + p("n", "1"), `{"paths":["a","b","c"],"n":1}`},
		{"CRLF around a value", bashSchema, p("command", "\r\nls -la\r\n"), `{"command":"ls -la"}`},
		// A model that forgets a closing tag: the value ends where the next
		// parameter starts.
		{"unterminated parameter", bashSchema, p("command", "ls\n")[:len(p("command", "ls\n"))-len("</parameter>")] + p("timeout", "5"), `{"command":"ls","timeout":5}`},
		{"unterminated child tag", readSchema, "<path>a.go</path>\n<limit>5", `{"path":"a.go","limit":5}`},
		// A value holding a tag with its own name keeps the whole element,
		// and later parameters are still found.
		{"nested child with the same name", writeSchema, "<content><note><content>x</content></note></content>\n<path>a.xml</path>", `{"content":"<note><content>x</content></note>","path":"a.xml"}`},
		{"JSON body with parameters", bashSchema, `{"name":"bash","parameters":{"command":"ls"}}`, `{"command":"ls"}`},
		{"JSON body with args", bashSchema, `{"name":"bash","args":{"command":"ls"}}`, `{"command":"ls"}`},
		{"JSON body with arguments as a string", bashSchema, `{"name":"bash","arguments":"{\"command\":\"ls\"}"}`, `{"command":"ls"}`},
		{"empty body", bashSchema, " \n ", `{}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args, perr := parseArguments(tc.body, sch(t, tc.schema), false, "")
			if perr != "" {
				t.Fatalf("error: %s", perr)
			}
			same(t, args, tc.want)
		})
	}
}

// Problems the model is told about, so it can fix the call.
func TestParseArgumentsReportsProblems(t *testing.T) {
	tests := []struct {
		name, schema, body string
		want               *regexp.Regexp
	}{
		{"broken JSON body", bashSchema, `{"command": "ls"`, regexp.MustCompile(`^The tool call body looked like JSON but did not parse: \S.*$`)},
		{"no parameters", bashSchema, "please run ls", regexp.MustCompile(`^Could not find any <parameter name="\.\.\."> tags in the tool call\.$`)},
		{"invalid object", looseSchema, `<parameter name="obj">{"a":</parameter>`, regexp.MustCompile(`^obj: invalid JSON object \(.+\)$`)},
		{"invalid list", looseSchema, `<parameter name="paths">[1,</parameter>`, regexp.MustCompile(`^paths: invalid JSON list \(.+\)$`)},
		{"item numbers", editSchema, `<parameter name="path">a</parameter><parameter name="edits"><item><old_text>a</old_text><new_text>b</new_text></item><item>{"old_text":</item></parameter>`,
			regexp.MustCompile(`^edits: item 2: invalid JSON object \(.+\)$`)},
		{"several problems", looseSchema, `<parameter name="obj">{"a":</parameter><parameter name="paths">[1,</parameter>`,
			regexp.MustCompile(`^obj: invalid JSON object \([^;]+\); paths: invalid JSON list \([^;]+\)$`)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, perr := parseArguments(tc.body, sch(t, tc.schema), false, "")
			if !tc.want.MatchString(perr) {
				t.Errorf("problem = %q, want %s", perr, tc.want)
			}
		})
	}
}

// TestSerializeToolCall pins the replayed form of earlier calls: strings
// raw (multi-line ones on their own lines), lists of objects as items, and
// anything else as JSON without HTML escaping.
func TestSerializeToolCall(t *testing.T) {
	tests := []struct{ name, args, want string }{
		{"every kind", `{"path":"a.go","content":"l1\nl2","edits":[{"old_text":"x\ny","new_text":"z","n":2}],"tags":["a","b"],"empty":[],"mixed":[{"a":1},2],"opts":{"k":"<&>"},"n":3,"flag":true,"none":null}`,
			"<tool_call name=\"edit\">\n" +
				"<parameter name=\"path\">a.go</parameter>\n" +
				"<parameter name=\"content\">\nl1\nl2\n</parameter>\n" +
				"<parameter name=\"edits\">\n<item>\n<old_text>\nx\ny\n</old_text>\n<new_text>z</new_text>\n<n>2</n>\n</item>\n</parameter>\n" +
				"<parameter name=\"tags\">[\"a\",\"b\"]</parameter>\n" +
				"<parameter name=\"empty\">[]</parameter>\n" +
				"<parameter name=\"mixed\">[{\"a\":1},2]</parameter>\n" +
				"<parameter name=\"opts\">{\"k\":\"<&>\"}</parameter>\n" +
				"<parameter name=\"n\">3</parameter>\n" +
				"<parameter name=\"flag\">true</parameter>\n" +
				"<parameter name=\"none\">null</parameter>\n" +
				"</tool_call>"},
		// Arguments that did not parse are stored as a JSON string; they
		// replay as a call without parameters.
		{"unparsed arguments", `"{\"command\" oops"`, "<tool_call name=\"edit\">\n</tool_call>"},
		{"not JSON", `{oops`, "<tool_call name=\"edit\">\n</tool_call>"},
		{"a list", `[1]`, "<tool_call name=\"edit\">\n</tool_call>"},
	}
	for _, tc := range tests {
		if got := serializeToolCall("edit", json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}
