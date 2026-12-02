package crawlpolicy

import "testing"

// One Acre Fund's Greenhouse boards are refused on every Greenhouse URL
// shape (board API, hosted board, embed), whatever the case or encoding;
// other boards on the same hosts, and the bare aggregate host, are not.
func TestGreenhouseBoardsForbidden(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"https://boards-api.greenhouse.io/v1/boards/oneacrefund/jobs?content=true", true},
		{"https://boards-api.greenhouse.io/v1/boards/oafkenya/jobs?content=true", true},
		{"https://boards-api.greenhouse.io/v1/boards/OneAcreFund/jobs/4012345", true},
		{"https://BOARDS-API.greenhouse.io./v1/boards/oafkenya/jobs", true},
		{"https://boards-api.greenhouse.io/v1/boards/%6Fafkenya/jobs", true},
		{"https://boards-api.greenhouse.io/v1/boards/jumia/../oafkenya/jobs", true},
		{"https://boards-api.greenhouse.io//v1//boards//oneacrefund/jobs", true},
		{"https://boards.greenhouse.io/oneacrefund", true},
		{"https://boards.greenhouse.io/oafkenya/jobs/4012345", true},
		{"https://job-boards.greenhouse.io/oneacrefund/jobs/1", true},
		{"https://job-boards.eu.greenhouse.io/oafkenya", true},
		{"https://boards.greenhouse.io/embed/job_board?for=oneacrefund", true},
		{"https://boards.greenhouse.io/embed/job_app?token=1&for=%6FafKenya", true},
		{"https://api.greenhouse.io/v1/boards/oneacrefund/jobs", true},
		// Other boards, the aggregate host and other platforms.
		{"https://boards-api.greenhouse.io", false},
		{"https://boards-api.greenhouse.io/", false},
		{"boards-api.greenhouse.io", false},
		{"https://boards-api.greenhouse.io/v1/boards/jumia/jobs?content=true", false},
		{"https://boards-api.greenhouse.io/v1/boards/oneacrefundx/jobs", false},
		{"https://boards.greenhouse.io/givedirectly/jobs/1?gh_src=oneacrefund", false},
		{"https://boards.greenhouse.io/embed/job_board?for=moniepoint", false},
		{"https://jobs.lever.co/oneacrefund", false},
		{"https://greenhouse.io.evil.test/oneacrefund", false},
		{"::not a url", false},
	}
	for _, tc := range cases {
		if got := TermsForbidden(tc.in); got != tc.want {
			t.Errorf("TermsForbidden(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// Every deny-list entry names its employer and quotes the terms it rests on.
func TestForbiddenGreenhouseBoards_Documented(t *testing.T) {
	list := ForbiddenGreenhouseBoards()
	if len(list) == 0 {
		t.Fatal("empty deny list")
	}
	for _, b := range list {
		if b.Board == "" || b.Employer == "" || b.Terms == "" {
			t.Errorf("incomplete entry %+v", b)
		}
	}
	list[0].Board = "mutated"
	if ForbiddenGreenhouseBoards()[0].Board == "mutated" {
		t.Error("ForbiddenGreenhouseBoards returned the list itself, not a copy")
	}
}
