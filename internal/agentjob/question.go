// question.go — a job's question to its owner. The job asks, yields, and
// waits; the owner answers by Discord reply or on the dashboard; only that
// job's next round sees the answer. One file per question under
// <data>/questions, so the sender and the pages never walk the job store.
package agentjob

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// QuestionWait is how long a job waits for an answer before it is woken
// without one.
const QuestionWait = 14 * 24 * time.Hour

const questionCorr = "owner:"

// Question is one question and, once it arrives, its answer.
type Question struct {
	ID         string `json:"id"`
	Job        string `json:"job"`
	Title      string `json:"title"`
	Owner      string `json:"owner,omitempty"`
	Text       string `json:"text"`
	AskedAt    string `json:"asked_at"`
	Answer     string `json:"answer,omitempty"`
	AnsweredAt string `json:"answered_at,omitempty"`
	Via        string `json:"via,omitempty"` // "discord" or "dashboard"
	// MsgID is the Discord message that carries the question; Marked is set
	// once that message says the question is no longer open.
	MsgID  string `json:"msg_id,omitempty"`
	Marked bool   `json:"marked,omitempty"`
}

// ErrNotOpen: the question was already answered, or its job stopped waiting.
var ErrNotOpen = errors.New("agentjob: that question is not open any more")

func (s *Store) questionDir() string {
	return filepath.Join(filepath.Dir(filepath.Dir(s.JobDir("x"))), "questions")
}

func (s *Store) questionPath(qid string) (string, error) {
	hexpart, ok := strings.CutPrefix(qid, "q-")
	if _, err := hex.DecodeString(hexpart); !ok || err != nil || len(hexpart) != 8 {
		return "", fmt.Errorf("agentjob: bad question id %q", qid)
	}
	return filepath.Join(s.questionDir(), qid+".json"), nil
}

// Ask parks the running job on a question to its owner. done is what the
// round has finished so far; it becomes the woken round's continuation.
func (s *Store) Ask(jobID, text, done string) (Question, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Question{}, errors.New("agentjob: empty question")
	}
	j, err := s.Get(jobID)
	if err != nil {
		return Question{}, err
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Question{}, err
	}
	now := time.Now().UTC()
	q := Question{ID: "q-" + hex.EncodeToString(b[:]), Job: jobID, Title: j.Title, Owner: j.Owner,
		Text: text, AskedAt: now.Format(time.RFC3339)}
	corr := questionCorr + q.ID
	until := now.Add(QuestionWait)
	if strings.TrimSpace(done) == "" {
		done = "- (nothing recorded)"
	}
	cont := &Continuation{JobID: jobID, Goal: j.Title, WaitOn: []string{corr},
		WaitUntil: until.Format(time.RFC3339), RoundCount: 1, At: q.AskedAt, Note: done}
	if prev, err := s.ReadContinuation(jobID); err == nil {
		cont.RoundCount = prev.RoundCount + 1
	}
	md := RenderContinuationMD(jobID, map[string]string{
		SectionGoal: j.Title, SectionDone: done,
		SectionFlight: "- " + corr + ": the owner's answer to: " + text,
		SectionNext:   "Read the owner's answer and carry on.",
	})
	if err := s.WriteFile(jobID, "continuation.md", []byte(md)); err != nil {
		return Question{}, err
	}
	if err := s.Yield(jobID, []string{corr}, until, "asked the owner: "+text); err != nil {
		return Question{}, err
	}
	if err := s.WriteContinuation(cont); err != nil {
		return Question{}, err
	}
	return q, s.writeQuestion(q)
}

func (s *Store) writeQuestion(q Question) error {
	path, err := s.questionPath(q.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeJSON(path, q)
}

// Question reads one question.
func (s *Store) Question(qid string) (Question, error) {
	var q Question
	path, err := s.questionPath(qid)
	if err != nil {
		return q, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return q, err
	}
	return q, json.Unmarshal(b, &q)
}

// Questions lists every question, oldest first.
func (s *Store) Questions() ([]Question, error) {
	ents, err := os.ReadDir(s.questionDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Question
	for _, e := range ents {
		qid, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if q, err := s.Question(qid); err == nil {
			out = append(out, q)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].AskedAt < out[b].AskedAt })
	return out, nil
}

// IsOpen reports whether q still wants an answer: unanswered, and its job
// is still waiting for it.
func (s *Store) IsOpen(q Question) bool {
	if q.AnsweredAt != "" {
		return false
	}
	j, err := s.Get(q.Job)
	return err == nil && j.Status == Waiting && slices.Contains(j.WaitOn, questionCorr+q.ID)
}

// UpdateQuestion changes a question under its lock.
func (s *Store) UpdateQuestion(qid string, change func(*Question) error) error {
	path, err := s.questionPath(qid)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	q, err := s.Question(qid)
	if err != nil {
		return err
	}
	if err := change(&q); err != nil {
		return err
	}
	return s.writeQuestion(q)
}

// AnswerQuestion records the owner's answer and wakes the job that asked.
// The first answer wins.
func (s *Store) AnswerQuestion(qid, answer, via string) (Question, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return Question{}, errors.New("agentjob: empty answer")
	}
	var out Question
	err := s.UpdateQuestion(qid, func(q *Question) error {
		if !s.IsOpen(*q) {
			return ErrNotOpen
		}
		q.Answer, q.Via, q.AnsweredAt = answer, via, time.Now().UTC().Format(time.RFC3339)
		out = *q
		return nil
	})
	if err != nil {
		return Question{}, err
	}
	corr := questionCorr + qid
	if err := s.RecordResult(out.Job, corr, "answered, see OWNER ANSWERS"); err != nil {
		return out, err
	}
	_, err = s.Wake(out.Job, corr)
	return out, err
}

// answersBlock is the prompt section with what the owner told this job.
func (s *Store) answersBlock(jobID string) string {
	qs, err := s.Questions()
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, q := range qs {
		if q.Job == jobID && q.AnsweredAt != "" {
			fmt.Fprintf(&b, "You asked: %s\nOwner answered (%s, %s): %s\n", q.Text, q.Via, q.AnsweredAt, q.Answer)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n=== OWNER ANSWERS (to this job's questions only) ===\n" + b.String()
}
