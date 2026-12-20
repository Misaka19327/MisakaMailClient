// Package imapclient connects to an IMAP server to read mail.
//
// Only implicit-TLS connections (port 993) are supported, which covers all
// built-in presets. Reading uses BODY.PEEK so messages are not marked as seen.
package imapclient

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/Misaka19327/MisakaMailClient/internal/message"
	"github.com/Misaka19327/MisakaMailClient/internal/provider"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// Conn is an authenticated IMAP connection.
type Conn struct {
	c *client.Client
}

// Dial connects to the server and authenticates.
func Dial(server provider.Server, email, password string) (*Conn, error) {
	addr := net.JoinHostPort(server.Host, strconv.Itoa(server.Port))
	var c *client.Client
	var err error
	if server.SSL {
		c, err = client.DialTLS(addr, &tls.Config{ServerName: server.Host})
	} else {
		c, err = client.Dial(addr)
	}
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", addr, err)
	}
	if err := c.Login(email, password); err != nil {
		c.Logout()
		return nil, fmt.Errorf("login: %w", err)
	}
	return &Conn{c: c}, nil
}

// Close logs out and closes the connection.
func (c *Conn) Close() {
	if c != nil && c.c != nil {
		c.c.Logout()
	}
}

// Envelope is a summary of a message in the inbox.
type Envelope struct {
	Seq            uint32 `json:"seq"`
	UID            uint32 `json:"uid,omitempty"`
	Subject        string `json:"subject"`
	From           string `json:"from"`
	FromName       string `json:"from_name,omitempty"`
	Date           string `json:"date"`
	Seen           bool   `json:"seen"`
	HasAttachments bool   `json:"has_attachments"`
}

// SearchOptions describes optional keyword/contact search and pagination for
// List. Empty Keyword/Contact disable those searches; UnreadOnly limits to
// unseen messages; Page/PageSize paginate the newest-first results.
//
// Keyword and contact searches are first attempted server-side via IMAP SEARCH;
// on servers that reject string search keys (e.g. Alibaba enterprise mail) they
// fall back to fetching message metadata and filtering locally, which can be
// slow on large mailboxes.
type SearchOptions struct {
	Keyword      string // substring match (like SQL %keyword%)
	KeywordScope string // "subject", "body", or "all" (subject or body)
	Contact      string // substring match against address fields
	ContactMode  string // "to" (To or Cc), "from" (From), or "any" (From/To/Cc)
	UnreadOnly   bool
	Page         int // 1-based page number; <1 is treated as page 1
	PageSize     int // messages per page; <=0 means no limit (all)
}

func (o SearchOptions) hasFilters() bool {
	return o.Keyword != "" || o.Contact != "" || o.UnreadOnly
}

func (o SearchOptions) needsBody() bool {
	return o.Keyword != "" && (o.KeywordScope == "body" || o.KeywordScope == "all")
}

// buildCriteria builds the IMAP search criteria for the server-side attempt.
// Keyword and contact searches are ANDed together; UnreadOnly adds an UNSEEN
// constraint.
func (o SearchOptions) buildCriteria() *imap.SearchCriteria {
	crit := imap.NewSearchCriteria()
	if o.Keyword != "" {
		kw := o.Keyword
		switch o.KeywordScope {
		case "body":
			crit.Body = append(crit.Body, kw)
		case "subject":
			crit.Header.Add("Subject", kw)
		default: // "all": subject OR body
			crit.Or = append(crit.Or, [2]*imap.SearchCriteria{
				headerCriteria("Subject", kw),
				&imap.SearchCriteria{Body: []string{kw}},
			})
		}
	}
	if o.Contact != "" {
		c := o.Contact
		to := headerCriteria("To", c)
		cc := headerCriteria("Cc", c)
		switch o.ContactMode {
		case "to":
			crit.Or = append(crit.Or, [2]*imap.SearchCriteria{to, cc})
		case "from":
			crit.Header.Add("From", c)
		default: // "any": from OR to OR cc
			crit.Or = append(crit.Or, [2]*imap.SearchCriteria{
				headerCriteria("From", c),
				&imap.SearchCriteria{Or: [][2]*imap.SearchCriteria{{to, cc}}},
			})
		}
	}
	if o.UnreadOnly {
		crit.WithoutFlags = append(crit.WithoutFlags, imap.SeenFlag)
	}
	return crit
}

// headerCriteria returns a criteria matching a single header field value
// (IMAP string search is a substring/contains match).
func headerCriteria(field, value string) *imap.SearchCriteria {
	c := imap.NewSearchCriteria()
	c.Header.Add(field, value)
	return c
}

// rawMessage is the fetched message data used for local filtering and output.
type rawMessage struct {
	seq            uint32
	uid            uint32
	subject        string
	from           string
	fromName       string
	to             []string // flattened names + addresses
	cc             []string
	date           string
	seen           bool
	hasAttachments bool
}

func (m rawMessage) toEnvelope() Envelope {
	return Envelope{
		Seq:            m.seq,
		UID:            m.uid,
		Subject:        m.subject,
		From:           m.from,
		FromName:       m.fromName,
		Date:           m.date,
		Seen:           m.seen,
		HasAttachments: m.hasAttachments,
	}
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func anyContainsFold(list []string, sub string) bool {
	for _, s := range list {
		if containsFold(s, sub) {
			return true
		}
	}
	return false
}

// matchesKeyword reports whether the keyword matches on metadata, and whether
// the body must still be checked (for "body" and "all" scopes).
func (m rawMessage) matchesKeyword(kw, scope string) (matched, needBody bool) {
	switch scope {
	case "body":
		return false, true
	case "subject":
		return containsFold(m.subject, kw), false
	default: // "all": subject OR body
		if containsFold(m.subject, kw) {
			return true, false
		}
		return false, true
	}
}

// matchesContact reports whether the contact matches the selected address
// fields. to/cc already contain both names and addresses.
func (m rawMessage) matchesContact(contact, mode string) bool {
	switch mode {
	case "from":
		return containsFold(m.from, contact) || containsFold(m.fromName, contact)
	case "to":
		return anyContainsFold(m.to, contact) || anyContainsFold(m.cc, contact)
	default: // "any"
		return m.matchesContact(contact, "from") || m.matchesContact(contact, "to")
	}
}

// addressSearchStrings flattens addresses into searchable strings (name and
// email address) for local filtering.
func addressSearchStrings(addrs []*imap.Address) []string {
	out := make([]string, 0, len(addrs)*2)
	for _, a := range addrs {
		if a == nil {
			continue
		}
		if a.PersonalName != "" {
			out = append(out, a.PersonalName)
		}
		if a.Address() != "" {
			out = append(out, a.Address())
		}
	}
	return out
}

// paginateSeqs returns the page-th slice of the given newest-first sequence
// numbers. pageSize<=0 returns all.
func paginateSeqs(seqs []uint32, page, pageSize int) []uint32 {
	if pageSize <= 0 {
		return seqs
	}
	if page < 1 {
		page = 1
	}
	start := (page - 1) * pageSize
	if start >= len(seqs) {
		return nil
	}
	end := start + pageSize
	if end > len(seqs) {
		end = len(seqs)
	}
	return seqs[start:end]
}

// paginateSlice returns the page-th slice of the given newest-first slice.
func paginateSlice[T any](s []T, page, pageSize int) []T {
	if pageSize <= 0 {
		return s
	}
	if page < 1 {
		page = 1
	}
	start := (page - 1) * pageSize
	if start >= len(s) {
		return nil
	}
	end := start + pageSize
	if end > len(s) {
		end = len(s)
	}
	return s[start:end]
}

// pageRange returns the [from, to] sequence range (inclusive) for the given
// 1-based page and page size, newest-first. ok is false when the page is empty.
func pageRange(total uint32, page, pageSize int) (from, to uint32, ok bool) {
	from, to = 1, total
	if pageSize <= 0 {
		return from, to, true
	}
	if page < 1 {
		page = 1
	}
	end := int(total) - (page-1)*pageSize
	if end < 1 {
		return 0, 0, false
	}
	start := end - pageSize + 1
	if start < 1 {
		start = 1
	}
	return uint32(start), uint32(end), true
}

// fetchMessages fetches envelope, flags, uid, internal date (and optionally the
// body structure) for the given sequence set. Messages are returned in server
// order (unsorted).
func (c *Conn) fetchMessages(seqset *imap.SeqSet, withBodyStructure bool) ([]rawMessage, error) {
	items := []imap.FetchItem{
		imap.FetchEnvelope,
		imap.FetchFlags,
		imap.FetchInternalDate,
		imap.FetchUid,
	}
	if withBodyStructure {
		items = append(items, imap.FetchBodyStructure)
	}

	msgs := make(chan *imap.Message, 100)
	done := make(chan error, 1)
	go func() {
		done <- c.c.Fetch(seqset, items, msgs)
	}()

	var out []rawMessage
	for m := range msgs {
		if m == nil {
			continue
		}
		rm := rawMessage{seq: m.SeqNum, uid: m.Uid}
		for _, f := range m.Flags {
			if f == imap.SeenFlag {
				rm.seen = true
			}
		}
		if m.BodyStructure != nil {
			rm.hasAttachments = detectAttachments(m.BodyStructure)
		}
		if m.Envelope != nil {
			rm.subject = m.Envelope.Subject
			if len(m.Envelope.From) > 0 {
				rm.from = m.Envelope.From[0].Address()
				rm.fromName = m.Envelope.From[0].PersonalName
			}
			rm.to = addressSearchStrings(m.Envelope.To)
			rm.cc = addressSearchStrings(m.Envelope.Cc)
			if !m.Envelope.Date.IsZero() {
				rm.date = m.Envelope.Date.Format("2006-01-02 15:04:05 -0700")
			}
		}
		if rm.date == "" && !m.InternalDate.IsZero() {
			rm.date = m.InternalDate.Format("2006-01-02 15:04:05 -0700")
		}
		out = append(out, rm)
	}
	if err := <-done; err != nil {
		return out, err
	}
	return out, nil
}

// fetchChunkSize is the number of messages fetched per command when streaming
// the mailbox newest-first for a client-side search. Small chunks keep each
// FETCH response small (some servers drop large responses) and let the search
// stop soon after the requested page is filled.
const fetchChunkSize = 100

// searchClientSide streams messages newest-first in chunks and filters locally,
// stopping once enough matches for the requested page have been collected. It
// is used when the server rejects IMAP string search keys.
func (c *Conn) searchClientSide(total uint32, opts SearchOptions) ([]rawMessage, error) {
	need := -1 // -1 means collect all matches
	if opts.PageSize > 0 {
		page := opts.Page
		if page < 1 {
			page = 1
		}
		need = page * opts.PageSize
	}

	var matches []rawMessage
	for end := int(total); end >= 1; end -= fetchChunkSize {
		if need > 0 && len(matches) >= need {
			break
		}
		from := end - fetchChunkSize + 1
		if from < 1 {
			from = 1
		}
		seqset := new(imap.SeqSet)
		seqset.AddRange(uint32(from), uint32(end))
		chunk, err := c.fetchMessages(seqset, false)
		if err != nil {
			return matches, err
		}
		sortRawDesc(chunk)
		filtered, err := c.filterLocal(chunk, opts)
		if err != nil {
			return matches, err
		}
		matches = append(matches, filtered...)
	}
	return matches, nil
}

// rawContainsKeyword reports whether a full RFC 822 message contains kw in its
// text or HTML body (headers are not searched).
func rawContainsKeyword(raw []byte, kw string) bool {
	pm, err := message.Parse(raw)
	if err != nil {
		return containsFold(string(raw), kw)
	}
	return containsFold(pm.TextBody, kw) || containsFold(pm.HTMLBody, kw)
}

// bodyMatches fetches the full messages for seqs and returns the set of sequence
// numbers whose text/HTML body contains kw.
func (c *Conn) bodyMatches(seqs []uint32, kw string) (map[uint32]bool, error) {
	if len(seqs) == 0 {
		return nil, nil
	}
	seqset := new(imap.SeqSet)
	for _, s := range seqs {
		seqset.AddNum(s)
	}

	section := &imap.BodySectionName{Peek: true}
	items := []imap.FetchItem{section.FetchItem()}

	msgs := make(chan *imap.Message, 100)
	done := make(chan error, 1)
	go func() {
		done <- c.c.Fetch(seqset, items, msgs)
	}()

	matches := make(map[uint32]bool)
	for m := range msgs {
		if m == nil {
			continue
		}
		lit := m.GetBody(section)
		if lit == nil {
			continue
		}
		raw, err := io.ReadAll(lit)
		if err != nil {
			continue
		}
		if rawContainsKeyword(raw, kw) {
			matches[m.SeqNum] = true
		}
	}
	if err := <-done; err != nil {
		return matches, err
	}
	return matches, nil
}

// filterLocal filters messages locally by unread/contact/keyword, fetching
// bodies only when the keyword scope requires it.
func (c *Conn) filterLocal(msgs []rawMessage, opts SearchOptions) ([]rawMessage, error) {
	var out []rawMessage
	var bodyCandidates []rawMessage
	needBody := opts.needsBody()

	for _, m := range msgs {
		if opts.UnreadOnly && m.seen {
			continue
		}
		if opts.Contact != "" && !m.matchesContact(opts.Contact, opts.ContactMode) {
			continue
		}
		if opts.Keyword == "" {
			out = append(out, m)
			continue
		}
		matched, bodyNeeded := m.matchesKeyword(opts.Keyword, opts.KeywordScope)
		if !bodyNeeded {
			if matched {
				out = append(out, m)
			}
			continue
		}
		if matched {
			out = append(out, m)
		} else {
			bodyCandidates = append(bodyCandidates, m)
		}
	}

	if needBody && len(bodyCandidates) > 0 {
		seqs := make([]uint32, len(bodyCandidates))
		for i, m := range bodyCandidates {
			seqs[i] = m.seq
		}
		bodyMatch, err := c.bodyMatches(seqs, opts.Keyword)
		if err != nil {
			return nil, err
		}
		for _, m := range bodyCandidates {
			if bodyMatch[m.seq] {
				out = append(out, m)
			}
		}
	}

	return out, nil
}

func sortRawDesc(msgs []rawMessage) {
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].seq > msgs[j].seq })
}

func toEnvelopes(msgs []rawMessage) []Envelope {
	out := make([]Envelope, len(msgs))
	for i, m := range msgs {
		out[i] = m.toEnvelope()
	}
	return out
}

// List lists messages in folder, newest first. When no search filters are set it
// fetches the requested page directly by sequence range. Keyword/contact/unread
// searches try server-side IMAP SEARCH first and, when the server rejects it,
// fall back to streaming the mailbox newest-first and filtering locally. folder
// is the raw mailbox name to SELECT (use ResolveFolder to map a user-supplied
// name such as "sent" to the raw name).
func (c *Conn) List(folder string, opts SearchOptions) ([]Envelope, error) {
	mbox, err := c.c.Select(folder, true)
	if err != nil {
		return nil, fmt.Errorf("select %s: %w", folder, err)
	}
	if mbox.Messages == 0 {
		return nil, nil
	}

	// Case 1: no filters — fetch the requested page directly.
	if !opts.hasFilters() {
		from, to, ok := pageRange(mbox.Messages, opts.Page, opts.PageSize)
		if !ok {
			return nil, nil
		}
		seqset := new(imap.SeqSet)
		seqset.AddRange(from, to)
		msgs, err := c.fetchMessages(seqset, true)
		if err != nil {
			return nil, err
		}
		sortRawDesc(msgs)
		return toEnvelopes(msgs), nil
	}

	// Try server-side SEARCH first.
	if seqs, searchErr := c.c.Search(opts.buildCriteria()); searchErr == nil {
		sort.Slice(seqs, func(i, j int) bool { return seqs[i] > seqs[j] })
		seqs = paginateSeqs(seqs, opts.Page, opts.PageSize)
		if len(seqs) == 0 {
			return nil, nil
		}
		seqset := new(imap.SeqSet)
		for _, s := range seqs {
			seqset.AddNum(s)
		}
		msgs, err := c.fetchMessages(seqset, true)
		if err != nil {
			return nil, err
		}
		sortRawDesc(msgs)
		return toEnvelopes(msgs), nil
	}

	// Server-side string search unsupported — fall back to streaming the mailbox
	// newest-first in chunks and filtering locally, stopping early once the
	// requested page is filled. This can still be slow for old matches.
	msgs, err := c.searchClientSide(mbox.Messages, opts)
	if err != nil {
		return nil, err
	}
	sortRawDesc(msgs)
	page := paginateSlice(msgs, opts.Page, opts.PageSize)
	if len(page) == 0 {
		return nil, nil
	}

	// Re-fetch the final page with body structure to report has_attachments.
	pageSet := new(imap.SeqSet)
	for _, m := range page {
		pageSet.AddNum(m.seq)
	}
	final, err := c.fetchMessages(pageSet, true)
	if err != nil {
		return nil, err
	}
	sortRawDesc(final)
	return toEnvelopes(final), nil
}

// detectAttachments reports whether the body structure contains any attachment
// parts (disposition "attachment", or a non-text part carrying a filename).
func detectAttachments(bs *imap.BodyStructure) bool {
	if bs == nil {
		return false
	}
	found := false
	bs.Walk(func(_ []int, part *imap.BodyStructure) bool {
		if part.Disposition == "attachment" {
			found = true
			return false
		}
		if part.MIMEType != "text" && part.MIMEType != "multipart" {
			if fn, _ := part.Filename(); fn != "" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// FetchRaw returns the full RFC 822 bytes of the message with the given
// sequence number in folder, without marking it as seen.
func (c *Conn) FetchRaw(folder string, seq uint32) ([]byte, error) {
	if _, err := c.c.Select(folder, true); err != nil {
		return nil, fmt.Errorf("select %s: %w", folder, err)
	}
	if seq == 0 {
		return nil, fmt.Errorf("invalid sequence number 0")
	}
	seqset := new(imap.SeqSet)
	seqset.AddNum(seq)

	section := &imap.BodySectionName{Peek: true}
	items := []imap.FetchItem{section.FetchItem()}

	msgs := make(chan *imap.Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.c.Fetch(seqset, items, msgs)
	}()

	var raw []byte
	for m := range msgs {
		if raw != nil || m == nil {
			continue
		}
		lit := m.GetBody(section)
		if lit != nil {
			raw, _ = io.ReadAll(lit)
		}
	}
	if err := <-done; err != nil {
		return nil, fmt.Errorf("fetch message %d: %w", seq, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("message %d not found", seq)
	}
	return raw, nil
}

// FetchEnvelope returns envelope-level metadata for a single message in
// folder, used to build reply headers without downloading the whole body.
func (c *Conn) FetchEnvelope(folder string, seq uint32) (*imap.Envelope, error) {
	if _, err := c.c.Select(folder, true); err != nil {
		return nil, fmt.Errorf("select %s: %w", folder, err)
	}
	seqset := new(imap.SeqSet)
	seqset.AddNum(seq)
	items := []imap.FetchItem{imap.FetchEnvelope}

	msgs := make(chan *imap.Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.c.Fetch(seqset, items, msgs)
	}()

	var env *imap.Envelope
	for m := range msgs {
		if m != nil {
			env = m.Envelope
		}
	}
	if err := <-done; err != nil {
		return nil, fmt.Errorf("fetch envelope %d: %w", seq, err)
	}
	if env == nil {
		return nil, fmt.Errorf("message %d not found", seq)
	}
	return env, nil
}
