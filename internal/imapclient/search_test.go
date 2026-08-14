package imapclient

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/emersion/go-imap"
)

func TestMatchesKeyword(t *testing.T) {
	m := rawMessage{subject: "【Java提测】测试用例评审"}
	tests := []struct {
		name         string
		scope        string
		kw           string
		wantMatched  bool
		wantNeedBody bool
	}{
		{"subject hit", "subject", "提测", true, false},
		{"subject miss", "subject", "不存在", false, false},
		{"body always needs body", "body", "提测", false, true},
		{"all subject hit", "all", "提测", true, false},
		{"all subject miss needs body", "all", "不存在", false, true},
		{"empty scope defaults all subject hit", "", "提测", true, false},
		{"case insensitive", "subject", "java提测", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			matched, needBody := m.matchesKeyword(tc.kw, tc.scope)
			if matched != tc.wantMatched || needBody != tc.wantNeedBody {
				t.Errorf("matchesKeyword(%q, %q) = (%v, %v), want (%v, %v)", tc.kw, tc.scope, matched, needBody, tc.wantMatched, tc.wantNeedBody)
			}
		})
	}
}

func TestMatchesContact(t *testing.T) {
	m := rawMessage{
		from:     "zhangzihan@hzhfzx.com",
		fromName: "张子涵",
		to:       []string{"liuyixin@hzhfzx.com", "刘一新"},
		cc:       []string{"wang@hzhfzx.com", "王"},
	}
	tests := []struct {
		name    string
		contact string
		mode    string
		want    bool
	}{
		{"from by address", "zhangzihan@hzhfzx.com", "from", true},
		{"from by name", "张子涵", "from", true},
		{"from miss", "nobody@x.com", "from", false},
		{"to by address", "liuyixin@hzhfzx.com", "to", true},
		{"to by name", "刘一新", "to", true},
		{"cc match", "wang@hzhfzx.com", "to", true},
		{"to miss", "nobody@x.com", "to", false},
		{"any from", "张子涵", "any", true},
		{"any to", "刘一新", "any", true},
		{"any cc", "wang@hzhfzx.com", "any", true},
		{"any miss", "nobody@x.com", "any", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := m.matchesContact(tc.contact, tc.mode); got != tc.want {
				t.Errorf("matchesContact(%q, %q) = %v, want %v", tc.contact, tc.mode, got, tc.want)
			}
		})
	}
}

func TestPaginateSeqs(t *testing.T) {
	all := make([]uint32, 45)
	for i := range all {
		all[i] = uint32(45 - i)
	}
	tests := []struct {
		name     string
		page     int
		pageSize int
		want     []uint32
	}{
		{"zero size returns all", 1, 0, all},
		{"first page", 1, 10, all[0:10]},
		{"third page", 3, 10, all[20:30]},
		{"partial last page", 5, 10, all[40:45]},
		{"page past end", 6, 10, nil},
		{"page below one", 0, 10, all[0:10]},
		{"negative page", -2, 10, all[0:10]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := paginateSeqs(all, tc.page, tc.pageSize)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("paginateSeqs(page=%d, size=%d) = %v, want %v", tc.page, tc.pageSize, got, tc.want)
			}
		})
	}
}

func TestPaginateSlice(t *testing.T) {
	s := []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	tests := []struct {
		name     string
		page     int
		pageSize int
		want     []int
	}{
		{"zero size returns all", 1, 0, s},
		{"first page", 1, 3, []int{10, 9, 8}},
		{"second page", 2, 3, []int{7, 6, 5}},
		{"partial last page", 4, 3, []int{1}},
		{"past end", 5, 3, nil},
		{"page below one", 0, 3, []int{10, 9, 8}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := paginateSlice(s, tc.page, tc.pageSize)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("paginateSlice(page=%d, size=%d) = %v, want %v", tc.page, tc.pageSize, got, tc.want)
			}
		})
	}
}

func formatCriteria(c *imap.SearchCriteria) string {
	return formatFields(c.Format())
}

func formatFields(fields []interface{}) string {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, formatField(f))
	}
	return strings.Join(parts, " ")
}

func formatField(f interface{}) string {
	switch v := f.(type) {
	case imap.RawString:
		return string(v)
	case string:
		return v
	case []interface{}:
		return "(" + formatFields(v) + ")"
	default:
		return fmt.Sprintf("%v", f)
	}
}

func TestBuildCriteria(t *testing.T) {
	tests := []struct {
		name string
		opts SearchOptions
		want string
	}{
		{"keyword subject", SearchOptions{Keyword: "报告", KeywordScope: "subject"}, "SUBJECT 报告"},
		{"keyword body", SearchOptions{Keyword: "报告", KeywordScope: "body"}, "BODY 报告"},
		{"keyword all", SearchOptions{Keyword: "报告", KeywordScope: "all"}, "OR (SUBJECT 报告) (BODY 报告)"},
		{"contact to", SearchOptions{Contact: "a@b.c", ContactMode: "to"}, "OR (TO a@b.c) (CC a@b.c)"},
		{"contact from", SearchOptions{Contact: "a@b.c", ContactMode: "from"}, "FROM a@b.c"},
		{"contact any", SearchOptions{Contact: "a@b.c", ContactMode: "any"}, "OR (FROM a@b.c) (OR (TO a@b.c) (CC a@b.c))"},
		{"unread only", SearchOptions{UnreadOnly: true}, "UNSEEN"},
		{"combined", SearchOptions{Keyword: "报告", KeywordScope: "all", Contact: "a@b.c", ContactMode: "any", UnreadOnly: true}, "UNSEEN OR (SUBJECT 报告) (BODY 报告) OR (FROM a@b.c) (OR (TO a@b.c) (CC a@b.c))"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := formatCriteria(tc.opts.buildCriteria())
			if got != tc.want {
				t.Errorf("buildCriteria() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPageRange(t *testing.T) {
	tests := []struct {
		name     string
		total    uint32
		page     int
		pageSize int
		from     uint32
		to       uint32
		ok       bool
	}{
		{"size zero is all", 100, 1, 0, 1, 100, true},
		{"page 1", 100, 1, 20, 81, 100, true},
		{"page 2", 100, 2, 20, 61, 80, true},
		{"page 5 full", 100, 5, 20, 1, 20, true},
		{"past end", 100, 6, 20, 0, 0, false},
		{"last partial page", 105, 6, 20, 1, 5, true},
		{"page below one", 100, 0, 20, 81, 100, true},
		{"fewer than page size", 5, 1, 20, 1, 5, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			from, to, ok := pageRange(tc.total, tc.page, tc.pageSize)
			if from != tc.from || to != tc.to || ok != tc.ok {
				t.Errorf("pageRange(%d, %d, %d) = (%d, %d, %v), want (%d, %d, %v)", tc.total, tc.page, tc.pageSize, from, to, ok, tc.from, tc.to, tc.ok)
			}
		})
	}
}
