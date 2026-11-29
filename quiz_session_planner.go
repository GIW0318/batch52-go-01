package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

var (
	ErrBadConfig         = errors.New("invalid session configuration")
	ErrDuplicateQuestion = errors.New("duplicate question id")
	ErrSessionExists     = errors.New("session already exists")
	ErrUnknownSession    = errors.New("session not found")
	ErrUnknownPlayer     = errors.New("player not registered in session")
	ErrPlayerLimit       = errors.New("session player limit reached")
	ErrQuestionLimit     = errors.New("session question limit reached")
	ErrQuestionNotFound  = errors.New("question not the active question")
	ErrAlreadyAnswered   = errors.New("question already answered")
	ErrPaused            = errors.New("session paused")
	ErrClosed            = errors.New("session closed")
	ErrBadChoice         = errors.New("choice index out of range")
	ErrQuotaExhausted    = errors.New("no question available under quotas")
	ErrAlreadyPaused     = errors.New("session already paused")
	ErrNotPaused         = errors.New("session is not paused")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	maxPlayers     = 64
	maxQuestions   = 500
	maxCategories  = 8
	snapshotFormat = "quiz-session-planner"
	snapshotVer    = 1
)

// Config is the immutable session setup supplied to Open.
type Config struct {
	MaxPlayers       int
	MaxQuestions     int
	Quotas           map[string]int
	QuestionDuration int64
	RepeatWindow     int
	StartDifficulty  int
	MinDifficulty    int
	MaxDifficulty    int
	Bank             []Question
}

// Question is one item in the session bank.
type Question struct {
	ID         string
	Category   string
	Difficulty int
	Choices    []string
	Answer     int
	Order      int
}

// Session is the public view of one opened session.
type Session struct {
	ID           string
	MaxPlayers   int
	MaxQuestions int
	Questions    int
	Answers      int
	Paused       bool
	Closed       bool
}

// Verdict is the outcome of one answer submission.
type Verdict struct {
	Correct    bool
	TimedOut   bool
	Score      int
	Difficulty int
}

// Row is one player line in the standings.
type Row struct {
	PlayerID string
	Score    int
	Answered int
	Correct  int
}

// Summary is the final report returned by Close.
type Summary struct {
	SessionID string
	Players   int
	Questions int
	Answers   int
	Correct   int
	Closed    bool
}

type activeQuestion struct {
	ID       string `json:"id"`
	IssuedAt int64  `json:"issued_at"`
	Deadline int64  `json:"deadline"`
	Resolved bool   `json:"resolved"`
}

type playerState struct {
	ID         string          `json:"id"`
	Difficulty int             `json:"difficulty"`
	Score      int             `json:"score"`
	Answered   int             `json:"answered"`
	Correct    int             `json:"correct"`
	Recent     []string        `json:"recent"`
	Current    *activeQuestion `json:"current,omitempty"`
	Handled    map[string]struct{}
}

type sessionState struct {
	id        string
	cfg       Config
	bankIndex map[string]int
	players   map[string]*playerState
	quotaUsed map[string]int
	questions int
	answers   int
	correct   int
	paused    bool
	pausedAt  int64
	closed    bool
}

// QuizSessionPlanner owns question sequencing and answer accounting.
type QuizSessionPlanner struct {
	mu       sync.Mutex
	now      int64
	sessions map[string]*sessionState
}

func NewQuizSessionPlanner() *QuizSessionPlanner {
	return &QuizSessionPlanner{sessions: make(map[string]*sessionState)}
}

func (q *QuizSessionPlanner) SetClock(now int64) {
	q.mu.Lock()
	q.now = now
	q.mu.Unlock()
}

func (q *QuizSessionPlanner) Open(sessionID string, cfg Config) (Session, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if sessionID == "" {
		return Session{}, ErrSessionExists
	}
	if _, exists := q.sessions[sessionID]; exists {
		return Session{}, ErrSessionExists
	}
	if err := validateConfig(cfg); err != nil {
		return Session{}, err
	}

	cfg = cloneConfig(cfg)
	if q.sessions == nil {
		q.sessions = make(map[string]*sessionState)
	}
	s := &sessionState{
		id:        sessionID,
		cfg:       cfg,
		bankIndex: buildBankIndex(cfg.Bank),
		players:   make(map[string]*playerState),
		quotaUsed: make(map[string]int),
	}
	q.sessions[sessionID] = s
	return publicSession(s), nil
}

func (q *QuizSessionPlanner) Next(sessionID, playerID string) (Question, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return Question{}, err
	}
	if s.closed {
		return Question{}, ErrClosed
	}
	if s.paused {
		return Question{}, ErrPaused
	}
	if playerID == "" {
		return Question{}, ErrUnknownPlayer
	}

	p, exists := s.players[playerID]
	if !exists {
		if len(s.players) >= s.cfg.MaxPlayers {
			return Question{}, ErrPlayerLimit
		}
		p = &playerState{
			ID:         playerID,
			Difficulty: s.cfg.StartDifficulty,
			Handled:    make(map[string]struct{}),
		}
		s.players[playerID] = p
	}

	if p.Current != nil && !p.Current.Resolved {
		idx, ok := s.bankIndex[p.Current.ID]
		if !ok {
			return Question{}, ErrQuestionNotFound
		}
		return cloneQuestion(s.cfg.Bank[idx]), nil
	}
	if s.questions >= s.cfg.MaxQuestions {
		return Question{}, ErrQuestionLimit
	}

	idx, ok := s.selectQuestion(p)
	if !ok {
		return Question{}, ErrQuotaExhausted
	}
	question := s.cfg.Bank[idx]

	s.questions++
	s.quotaUsed[question.Category]++
	if s.cfg.RepeatWindow > 0 {
		p.Recent = append(p.Recent, question.ID)
		if len(p.Recent) > s.cfg.RepeatWindow {
			p.Recent = append([]string(nil), p.Recent[len(p.Recent)-s.cfg.RepeatWindow:]...)
		}
	}
	p.Current = &activeQuestion{
		ID:       question.ID,
		IssuedAt: q.now,
		Deadline: q.now + s.cfg.QuestionDuration,
	}
	return cloneQuestion(question), nil
}

func (q *QuizSessionPlanner) Answer(sessionID, playerID, questionID string, choice int, at int64) (Verdict, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return Verdict{}, err
	}
	if s.closed {
		return Verdict{}, ErrClosed
	}
	if s.paused {
		return Verdict{}, ErrPaused
	}
	if playerID == "" {
		return Verdict{}, ErrUnknownPlayer
	}
	p, exists := s.players[playerID]
	if !exists {
		return Verdict{}, ErrUnknownPlayer
	}
	if p.Current == nil || p.Current.ID != questionID {
		if _, handled := p.Handled[questionID]; handled {
			return Verdict{}, ErrAlreadyAnswered
		}
		return Verdict{}, ErrQuestionNotFound
	}
	if p.Current.Resolved {
		return Verdict{}, ErrAlreadyAnswered
	}

	idx, ok := s.bankIndex[questionID]
	if !ok {
		return Verdict{}, ErrQuestionNotFound
	}
	question := s.cfg.Bank[idx]
	if choice < 0 || choice >= len(question.Choices) {
		return Verdict{}, ErrBadChoice
	}

	submittedAt := at
	if q.now > submittedAt {
		submittedAt = q.now
	}
	timedOut := submittedAt > p.Current.Deadline
	correct := !timedOut && choice == question.Answer
	score := 0

	p.Current.Resolved = true
	p.Handled[questionID] = struct{}{}
	p.Answered++
	s.answers++
	if correct {
		score = question.Difficulty * 10
		p.Score += score
		p.Correct++
		s.correct++
		if p.Difficulty < s.cfg.MaxDifficulty {
			p.Difficulty++
		}
	} else {
		if p.Difficulty > s.cfg.MinDifficulty {
			p.Difficulty--
		}
	}

	return Verdict{
		Correct:    correct,
		TimedOut:   timedOut,
		Score:      score,
		Difficulty: question.Difficulty,
	}, nil
}

func (q *QuizSessionPlanner) Skip(sessionID, playerID, questionID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return err
	}
	if s.closed {
		return ErrClosed
	}
	if s.paused {
		return ErrPaused
	}
	if playerID == "" {
		return ErrUnknownPlayer
	}
	p, exists := s.players[playerID]
	if !exists {
		return ErrUnknownPlayer
	}
	if p.Current == nil || p.Current.ID != questionID {
		if _, handled := p.Handled[questionID]; handled {
			return ErrAlreadyAnswered
		}
		return ErrQuestionNotFound
	}
	if p.Current.Resolved {
		return ErrAlreadyAnswered
	}

	p.Current.Resolved = true
	p.Handled[questionID] = struct{}{}
	p.Answered++
	s.answers++
	return nil
}

func (q *QuizSessionPlanner) Standings(sessionID string) ([]Row, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(s.players))
	for _, p := range s.players {
		rows = append(rows, Row{
			PlayerID: p.ID,
			Score:    p.Score,
			Answered: p.Answered,
			Correct:  p.Correct,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].PlayerID < rows[j].PlayerID
	})
	return rows, nil
}

func (q *QuizSessionPlanner) Pause(sessionID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return err
	}
	if s.closed {
		return ErrClosed
	}
	if s.paused {
		return ErrAlreadyPaused
	}
	s.paused = true
	s.pausedAt = q.now
	return nil
}

func (q *QuizSessionPlanner) Resume(sessionID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return err
	}
	if s.closed {
		return ErrClosed
	}
	if !s.paused {
		return ErrNotPaused
	}

	pausedFor := q.now - s.pausedAt
	if pausedFor < 0 {
		pausedFor = 0
	}
	if pausedFor > 0 {
		for _, p := range s.players {
			if p.Current == nil || p.Current.Resolved {
				continue
			}
			if s.pausedAt <= p.Current.Deadline {
				p.Current.Deadline += pausedFor
			}
		}
	}
	s.paused = false
	s.pausedAt = 0
	return nil
}

func (q *QuizSessionPlanner) Close(sessionID string) (Summary, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	s, err := q.getSession(sessionID)
	if err != nil {
		return Summary{}, err
	}
	if s.closed {
		return Summary{}, ErrClosed
	}
	s.closed = true
	return Summary{
		SessionID: s.id,
		Players:   len(s.players),
		Questions: s.questions,
		Answers:   s.answers,
		Correct:   s.correct,
		Closed:    true,
	}, nil
}

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	State    json.RawMessage `json:"state"`
	Checksum string          `json:"checksum"`
}

type plannerSnapshot struct {
	Now      int64             `json:"now"`
	Sessions []sessionSnapshot `json:"sessions"`
}

type sessionSnapshot struct {
	ID        string           `json:"id"`
	Config    Config           `json:"config"`
	Players   []playerSnapshot `json:"players"`
	QuotaUsed map[string]int   `json:"quota_used"`
	Questions int              `json:"questions"`
	Answers   int              `json:"answers"`
	Correct   int              `json:"correct"`
	Paused    bool             `json:"paused"`
	PausedAt  int64            `json:"paused_at"`
	Closed    bool             `json:"closed"`
}

type playerSnapshot struct {
	ID         string          `json:"id"`
	Difficulty int             `json:"difficulty"`
	Score      int             `json:"score"`
	Answered   int             `json:"answered"`
	Correct    int             `json:"correct"`
	Recent     []string        `json:"recent"`
	Handled    []string        `json:"handled"`
	Current    *activeQuestion `json:"current,omitempty"`
}

func (q *QuizSessionPlanner) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	state := plannerSnapshot{Now: q.now, Sessions: make([]sessionSnapshot, 0, len(q.sessions))}
	ids := make([]string, 0, len(q.sessions))
	for id := range q.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := q.sessions[id]
		ss := sessionSnapshot{
			ID:        s.id,
			Config:    cloneConfig(s.cfg),
			Players:   make([]playerSnapshot, 0, len(s.players)),
			QuotaUsed: cloneIntMap(s.quotaUsed),
			Questions: s.questions,
			Answers:   s.answers,
			Correct:   s.correct,
			Paused:    s.paused,
			PausedAt:  s.pausedAt,
			Closed:    s.closed,
		}
		playerIDs := make([]string, 0, len(s.players))
		for playerID := range s.players {
			playerIDs = append(playerIDs, playerID)
		}
		sort.Strings(playerIDs)
		for _, playerID := range playerIDs {
			p := s.players[playerID]
			handled := make([]string, 0, len(p.Handled))
			for questionID := range p.Handled {
				handled = append(handled, questionID)
			}
			sort.Strings(handled)
			ps := playerSnapshot{
				ID:         p.ID,
				Difficulty: p.Difficulty,
				Score:      p.Score,
				Answered:   p.Answered,
				Correct:    p.Correct,
				Recent:     append([]string(nil), p.Recent...),
				Handled:    handled,
			}
			if p.Current != nil {
				current := *p.Current
				ps.Current = &current
			}
			ss.Players = append(ss.Players, ps)
		}
		state.Sessions = append(state.Sessions, ss)
	}

	raw, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVer,
		State:    raw,
		Checksum: snapshotChecksum(raw),
	}
	return json.Marshal(envelope)
}

func (q *QuizSessionPlanner) Restore(data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVer ||
		len(envelope.State) == 0 || bytes.Equal(envelope.State, []byte("null")) ||
		envelope.Checksum != snapshotChecksum(envelope.State) {
		return ErrBadSnapshot
	}

	var state plannerSnapshot
	decoder := json.NewDecoder(bytes.NewReader(envelope.State))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}

	sessions, err := restoreSessions(state.Sessions)
	if err != nil {
		return ErrBadSnapshot
	}
	q.now = state.Now
	q.sessions = sessions
	return nil
}

func validateConfig(cfg Config) error {
	if cfg.MaxPlayers < 1 || cfg.MaxPlayers > maxPlayers {
		return ErrBadConfig
	}
	if cfg.MaxQuestions < 1 || cfg.MaxQuestions > maxQuestions {
		return ErrBadConfig
	}
	if len(cfg.Quotas) < 1 || len(cfg.Quotas) > maxCategories {
		return ErrBadConfig
	}
	quotaSum := 0
	maxInt := int(^uint(0) >> 1)
	for _, quota := range cfg.Quotas {
		if quota < 0 || quota > maxInt-quotaSum {
			return ErrBadConfig
		}
		quotaSum += quota
	}
	if quotaSum < cfg.MaxQuestions {
		return ErrBadConfig
	}
	if cfg.QuestionDuration <= 0 {
		return ErrBadConfig
	}
	if cfg.RepeatWindow < 0 || cfg.RepeatWindow > cfg.MaxQuestions {
		return ErrBadConfig
	}
	if cfg.MinDifficulty > cfg.MaxDifficulty ||
		cfg.StartDifficulty < cfg.MinDifficulty ||
		cfg.StartDifficulty > cfg.MaxDifficulty {
		return ErrBadConfig
	}
	if len(cfg.Bank) == 0 {
		return ErrBadConfig
	}

	seen := make(map[string]struct{}, len(cfg.Bank))
	for _, question := range cfg.Bank {
		if _, exists := seen[question.ID]; exists {
			return ErrDuplicateQuestion
		}
		seen[question.ID] = struct{}{}
	}
	return nil
}

func (q *QuizSessionPlanner) getSession(sessionID string) (*sessionState, error) {
	s, exists := q.sessions[sessionID]
	if !exists {
		return nil, ErrUnknownSession
	}
	return s, nil
}

func (s *sessionState) selectQuestion(p *playerState) (int, bool) {
	recent := make(map[string]struct{}, len(p.Recent))
	for _, id := range p.Recent {
		recent[id] = struct{}{}
	}

	best := -1
	consider := func(difficulty int) bool {
		for idx, question := range s.cfg.Bank {
			if question.Difficulty != difficulty {
				continue
			}
			if p.Current != nil && p.Current.ID == question.ID {
				continue
			}
			if s.quotaUsed[question.Category] >= s.cfg.Quotas[question.Category] {
				continue
			}
			if _, blocked := recent[question.ID]; blocked {
				continue
			}
			if best < 0 || question.Order < s.cfg.Bank[best].Order ||
				(question.Order == s.cfg.Bank[best].Order && question.ID < s.cfg.Bank[best].ID) {
				best = idx
			}
		}
		return best >= 0
	}

	if consider(p.Difficulty) {
		return best, true
	}
	for difficulty := p.Difficulty - 1; difficulty >= s.cfg.MinDifficulty; difficulty-- {
		if consider(difficulty) {
			return best, true
		}
	}
	for difficulty := p.Difficulty + 1; difficulty <= s.cfg.MaxDifficulty; difficulty++ {
		if consider(difficulty) {
			return best, true
		}
	}
	return -1, false
}

func publicSession(s *sessionState) Session {
	return Session{
		ID:           s.id,
		MaxPlayers:   s.cfg.MaxPlayers,
		MaxQuestions: s.cfg.MaxQuestions,
		Questions:    s.questions,
		Answers:      s.answers,
		Paused:       s.paused,
		Closed:       s.closed,
	}
}

func cloneConfig(cfg Config) Config {
	out := cfg
	if cfg.Quotas != nil {
		out.Quotas = cloneIntMap(cfg.Quotas)
	}
	if cfg.Bank != nil {
		out.Bank = make([]Question, len(cfg.Bank))
		for i, question := range cfg.Bank {
			out.Bank[i] = cloneQuestion(question)
		}
	}
	return out
}

func cloneQuestion(question Question) Question {
	out := question
	if question.Choices != nil {
		out.Choices = append([]string(nil), question.Choices...)
	}
	return out
}

func cloneIntMap(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func buildBankIndex(bank []Question) map[string]int {
	index := make(map[string]int, len(bank))
	for i, question := range bank {
		index[question.ID] = i
	}
	return index
}

func snapshotChecksum(state []byte) string {
	hash := sha256.New()
	hash.Write([]byte(snapshotFormat))
	hash.Write([]byte{0})
	hash.Write(state)
	return hex.EncodeToString(hash.Sum(nil))
}

func restoreSessions(snapshots []sessionSnapshot) (map[string]*sessionState, error) {
	sessions := make(map[string]*sessionState, len(snapshots))
	for _, ss := range snapshots {
		if ss.ID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := sessions[ss.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if err := validateConfig(ss.Config); err != nil {
			return nil, ErrBadSnapshot
		}
		if ss.Questions < 0 || ss.Questions > ss.Config.MaxQuestions ||
			ss.Answers < 0 || ss.Answers > ss.Questions ||
			ss.Correct < 0 || ss.Correct > ss.Answers {
			return nil, ErrBadSnapshot
		}
		if len(ss.Players) > ss.Config.MaxPlayers {
			return nil, ErrBadSnapshot
		}

		s := &sessionState{
			id:        ss.ID,
			cfg:       cloneConfig(ss.Config),
			bankIndex: buildBankIndex(ss.Config.Bank),
			players:   make(map[string]*playerState, len(ss.Players)),
			quotaUsed: make(map[string]int, len(ss.QuotaUsed)),
			questions: ss.Questions,
			answers:   ss.Answers,
			correct:   ss.Correct,
			paused:    ss.Paused,
			pausedAt:  ss.PausedAt,
			closed:    ss.Closed,
		}

		usedTotal := 0
		for category, used := range ss.QuotaUsed {
			quota, exists := s.cfg.Quotas[category]
			if !exists || used < 0 || used > quota || used > int(^uint(0)>>1)-usedTotal {
				return nil, ErrBadSnapshot
			}
			usedTotal += used
			s.quotaUsed[category] = used
		}
		if usedTotal != s.questions {
			return nil, ErrBadSnapshot
		}

		answeredTotal := 0
		correctTotal := 0
		for _, ps := range ss.Players {
			if ps.ID == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := s.players[ps.ID]; exists {
				return nil, ErrBadSnapshot
			}
			if ps.Difficulty < s.cfg.MinDifficulty || ps.Difficulty > s.cfg.MaxDifficulty ||
				ps.Answered < 0 || ps.Correct < 0 || ps.Correct > ps.Answered {
				return nil, ErrBadSnapshot
			}
			if len(ps.Recent) > s.cfg.RepeatWindow {
				return nil, ErrBadSnapshot
			}
			recentSeen := make(map[string]struct{}, len(ps.Recent))
			for _, questionID := range ps.Recent {
				if _, exists := s.bankIndex[questionID]; !exists {
					return nil, ErrBadSnapshot
				}
				if _, duplicate := recentSeen[questionID]; duplicate {
					return nil, ErrBadSnapshot
				}
				recentSeen[questionID] = struct{}{}
			}
			if ps.Current != nil {
				if _, exists := s.bankIndex[ps.Current.ID]; !exists || ps.Current.Deadline < ps.Current.IssuedAt {
					return nil, ErrBadSnapshot
				}
			}

			p := &playerState{
				ID:         ps.ID,
				Difficulty: ps.Difficulty,
				Score:      ps.Score,
				Answered:   ps.Answered,
				Correct:    ps.Correct,
				Recent:     append([]string(nil), ps.Recent...),
				Handled:    make(map[string]struct{}, len(ps.Handled)),
			}
			for _, questionID := range ps.Handled {
				if _, exists := s.bankIndex[questionID]; !exists {
					return nil, ErrBadSnapshot
				}
				p.Handled[questionID] = struct{}{}
			}
			if ps.Current != nil {
				current := *ps.Current
				p.Current = &current
			}
			s.players[p.ID] = p
			answeredTotal += p.Answered
			correctTotal += p.Correct
		}
		if answeredTotal != s.answers || correctTotal != s.correct {
			return nil, ErrBadSnapshot
		}
		sessions[ss.ID] = s
	}
	return sessions, nil
}
