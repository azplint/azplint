package capture

import "testing"

// masker is of made-up names.
var masker, _ = NewMasker(Names{
	Org: "contoso", GitHubOwner: "octo", Hidden: []string{"someone"},
	IDs: map[string]string{
		"0a1b2c3d-0000-4000-8000-000000000001":     "11111111-1111-1111-1111-111111111111",
		"abcdefabcdefabcdefabcdefabcdefabcdefabcd": "1111111111111111111111111111111111111111",
	},
})

func TestMask(t *testing.T) {
	for _, tt := range []struct{ real, masked string }{
		{"https://dev.azure.com/contoso/project/_git/pipelines", "https://dev.azure.com/org/project/_git/pipelines"},
		{"https://dev.azure.com/CONTOSO/", "https://dev.azure.com/ORG/"},
		{"{repository: o, type: github, name: octo/templates, endpoint: github}", "{repository: o, type: github, name: owner/templates, endpoint: github}"},
		{"projectId=0a1b2c3d-0000-4000-8000-000000000001 abcdefabcdefabcdefabcdefabcdefabcdefabcd", "projectId=11111111-1111-1111-1111-111111111111 1111111111111111111111111111111111111111"},
		{"name: org, owner: me, source: owner.pipelines", "name: org, owner: me, source: owner.pipelines"}, // the names as they are
		{"x: 0a1b2c3d-0000-4000-8000-0000000000011", "x: 0a1b2c3d-0000-4000-8000-0000000000011"},           // not a whole id
	} {
		if got := masker.Mask(tt.real); got != tt.masked {
			t.Errorf("Mask(%q) = %q, want %q", tt.real, got, tt.masked)
		}
		if got := masker.Unmask(tt.masked); got != tt.real {
			t.Errorf("Unmask(%q) = %q, want %q", tt.masked, got, tt.real)
		}
	}
	if _, err := NewMasker(Names{Org: "contoso"}); err == nil {
		t.Error("no error without the owner")
	}
}

// TestMaskError: a column after a name moves by what masking does to it.
func TestMaskError(t *testing.T) {
	files := map[string]string{"/azure-pipelines.yml": "resources:\n  repositories:\n  - {repository: o, type: github, name: octo/templates, ref: [a]}\n"}
	got := masker.MaskError("/azure-pipelines.yml (Line: 3, Col: 58): A sequence was not expected\n(Line: 3, Col: 58): again\n/other.yml (Line: 1, Col: 9): x octo/", files)
	want := "/azure-pipelines.yml (Line: 3, Col: 59): A sequence was not expected\n(Line: 3, Col: 59): again\n/other.yml (Line: 1, Col: 9): x owner/"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
