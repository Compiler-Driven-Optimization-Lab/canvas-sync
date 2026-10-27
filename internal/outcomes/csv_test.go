package outcomes

import (
	"strings"
	"testing"
)

const sample = `vendor_guid,object_type,title,description,display_name,calculation_method,calculation_int,mastery_points,parent_guids,workflow_state,ratings,,,,,
caches,group,Caches,Outcomes about caches,,,,,,,,,,,,
co1,outcome,Explain cache behaviour,<p>Explain it.</p>,CO1,decaying_average,65,3,caches,,4,Exceeds,3,Meets,0,Does not meet
co2,outcome,"Analyse hit rates, and misses",,,highest,,,caches,active,1,Yes,0,No
`

func TestParse(t *testing.T) {
	s, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	co1, ok := s.Find("co1")
	if !ok || co1.DisplayName() != "CO1" || co1.Title() != "Explain cache behaviour" || len(co1.Ratings) != 3 ||
		co1.Ratings[2] != (Rating{"0", "Does not meet"}) || co1.Parents()[0] != "caches" || co1.Line != 3 {
		t.Errorf("co1 = %+v", co1)
	}
	if co2, _ := s.Find("co2"); co2.DisplayName() != "Analyse hit rates, and misses" {
		t.Errorf("co2 display name = %q", co2.DisplayName())
	}
	if g, _ := s.Find("caches"); !g.IsGroup() {
		t.Error("caches is not a group")
	}
	// Write gives a file that parses to the same rows.
	again, err := Parse(Write(s.Rows))
	if err != nil {
		t.Fatalf("%v\n%s", err, Write(s.Rows))
	}
	if string(Write(again.Rows)) != string(Write(s.Rows)) {
		t.Errorf("writing twice differs:\n%s", Write(again.Rows))
	}
}

func TestParseErrors(t *testing.T) {
	head := "vendor_guid,object_type,title,calculation_method,calculation_int,parent_guids,ratings\n"
	for name, body := range map[string]string{
		"spaces in guid":      "co 1,outcome,T,,,,\n",
		"no title":            "co1,outcome,,,,,\n",
		"twice":               "co1,outcome,T,,,,\nco1,outcome,T,,,,\n",
		"bad type":            "co1,goal,T,,,,\n",
		"parent later":        "co1,outcome,T,,,g,\ng,group,G,,,,\n",
		"parent not a group":  "a,outcome,A,,,,\nb,outcome,B,,,a,\n",
		"unknown method":      "co1,outcome,T,median,,,\n",
		"int out of range":    "co1,outcome,T,n_mastery,20,,\n",
		"int for highest":     "co1,outcome,T,highest,3,,\n",
		"ratings rise":        "co1,outcome,T,,,,1,Low,4,High\n",
		"group with a method": "g,group,G,highest,,,\n",
		"points not a number": "co1,outcome,T,,,,many,Lots\n",
	} {
		if _, err := Parse([]byte(head + body)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for name, file := range map[string]string{
		"missing column": "vendor_guid,title\nco1,T\n",
		"unknown column": "vendor_guid,object_type,title,colour\nco1,outcome,T,red\n",
		"after ratings":  "vendor_guid,object_type,title,ratings,,colour\n",
		"empty":          "",
	} {
		if _, err := Parse([]byte(file)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// Every bad row is reported, with its line.
	_, err := Parse([]byte(head + "a b,outcome,T,,,,\nok,outcome,T,,,,\nc,goal,T,,,,\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2:") || !strings.Contains(err.Error(), "line 4:") {
		t.Errorf("err = %v", err)
	}
}
