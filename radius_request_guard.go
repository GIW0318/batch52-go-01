package task

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidClient               = errors.New("invalid client registration")
	ErrClientExists                = errors.New("client already registered")
	ErrUnknownClient               = errors.New("unknown nas client")
	ErrInvalidRequest              = errors.New("invalid radius request")
	ErrBadAuthenticator            = errors.New("request authenticator mismatch")
	ErrMissingMessageAuthenticator = errors.New("message-authenticator attribute missing")
	ErrBadMessageAuthenticator     = errors.New("message-authenticator mismatch")
	ErrInvalidReservation          = errors.New("invalid reservation")
	ErrDuplicateRequest            = errors.New("request already reserved")
	ErrUnknownRequest              = errors.New("unknown reservation")
	ErrProxyLoop                   = errors.New("proxy loop detected")
	ErrInvalidProxyPolicy          = errors.New("invalid proxy policy")
	ErrBadSnapshot                 = errors.New("malformed snapshot payload")
)

// RADIUS packet codes used by the guard.
const (
	CodeAccessRequest = 1
	CodeAccessAccept  = 2
	CodeAccessReject  = 3
)

// Attribute types understood by the guard.
const (
	AttributeUserName             = 1
	AttributeProxyState           = 33
	AttributeMessageAuthenticator = 80
)

// Defaults applied when a policy or option leaves the value unset.
const (
	DefaultMaxProxyHops    = 8
	DefaultRetransmitTTL   = int64(30)
	DefaultUnitsPerRequest = int64(1)
)

// ReasonAccepted is reported on every decision and response that passed all checks.
const ReasonAccepted = "accepted"

const (
	snapshotMagic   = "RRG1"
	snapshotVersion = 1
	snapshotSumLen  = sha256.Size
)

// Attribute is one RADIUS attribute in wire order.
type Attribute struct {
	Type  int
	Value []byte
}

// Request is one inbound Access-Request as received by the guard.
type Request struct {
	NAS           string
	Source        string
	Identifier    uint8
	Authenticator [16]byte
	Attributes    []Attribute
}

// ClientOptions is the per-NAS registration record.
type ClientOptions struct {
	Label                       string
	RequireMessageAuthenticator bool
	UnitsPerRequest             int64
}

// Decision is the outcome of Verify.
type Decision struct {
	Allowed    bool
	NAS        string
	Source     string
	Identifier uint8
	Reason     string
	Checks     []string
}

// Response is the reply kept for retransmission and returned by Handle.
type Response struct {
	Code         int
	Identifier   uint8
	Source       string
	Reason       string
	ChargedUnits int64
	Attributes   []Attribute
}

// LoopInfo describes the proxy chain carried by a request.
type LoopInfo struct {
	Depth   int
	MaxHops int
	States  []string
}

// ProxyPolicy holds the proxy chain limits.
type ProxyPolicy struct {
	MaxHops int
}

// Statistics counts accepted, rejected and retransmitted requests per NAS.
type Statistics struct {
	Accepted      int
	Rejected      int
	Retransmitted int
	ChargedUnits  int64
}

type clientRecord struct {
	secret string
	opts   ClientOptions
}

type reservation struct {
	expiresAt time.Time
	completed bool
	response  Response
}

// RadiusRequestGuard admits RADIUS requests for a set of NAS clients.
type RadiusRequestGuard struct {
	mu sync.Mutex

	clock    time.Time
	clockSet bool

	clients      map[string]clientRecord
	reservations map[string]*reservation
	policy       ProxyPolicy
	stats        map[string]Statistics
}

// NewRadiusRequestGuard returns an empty guard with the default proxy policy.
func NewRadiusRequestGuard() *RadiusRequestGuard {
	return &RadiusRequestGuard{
		clients:      make(map[string]clientRecord),
		reservations: make(map[string]*reservation),
		policy:       ProxyPolicy{MaxHops: DefaultMaxProxyHops},
		stats:        make(map[string]Statistics),
	}
}

// SetNow overrides the clock used for reservation expiry.
func (g *RadiusRequestGuard) SetNow(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clock = now
	g.clockSet = true
}

// RegisterClient adds one NAS with its shared secret and options.
func (g *RadiusRequestGuard) RegisterClient(nasID string, secret string, opts ClientOptions) error {
	if strings.TrimSpace(nasID) == "" || strings.TrimSpace(secret) == "" || opts.UnitsPerRequest < 0 {
		return ErrInvalidClient
	}
	if opts.UnitsPerRequest == 0 {
		opts.UnitsPerRequest = DefaultUnitsPerRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	if _, exists := g.clients[nasID]; exists {
		return ErrClientExists
	}
	g.clients[nasID] = clientRecord{secret: secret, opts: opts}
	g.stats[nasID] = Statistics{}
	return nil
}

// Client returns the registered options of one NAS.
func (g *RadiusRequestGuard) Client(nasID string) (ClientOptions, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	client, ok := g.clients[nasID]
	if !ok {
		return ClientOptions{}, false
	}
	return client.opts, true
}

// Verify validates the request authenticator and message authenticator.
func (g *RadiusRequestGuard) Verify(req Request) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	client, ok := g.clients[req.NAS]
	if !ok {
		return Decision{}, ErrUnknownClient
	}
	return g.verifyLocked(req, client)
}

// Handle verifies, checks the proxy chain and produces the idempotent reply.
func (g *RadiusRequestGuard) Handle(req Request) (Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	client, ok := g.clients[req.NAS]
	if !ok {
		return Response{}, ErrUnknownClient
	}

	decision, err := g.verifyLocked(req, client)
	if err != nil {
		g.rejectLocked(req.NAS)
		return Response{}, err
	}
	if _, err := g.loopStateLocked(req); err != nil {
		g.rejectLocked(req.NAS)
		return Response{}, err
	}

	now := g.nowLocked()
	key := requestReservationKey(req.NAS, req.Source, req.Identifier)
	if previous, exists := g.reservations[key]; exists && now.Before(previous.expiresAt) {
		if previous.completed {
			stats := g.stats[req.NAS]
			stats.Retransmitted++
			g.stats[req.NAS] = stats
			return cloneResponse(previous.response), nil
		}
		g.rejectLocked(req.NAS)
		return Response{}, ErrDuplicateRequest
	}

	units := client.opts.UnitsPerRequest
	if units <= 0 {
		units = DefaultUnitsPerRequest
	}
	response := Response{
		Code:         CodeAccessAccept,
		Identifier:   decision.Identifier,
		Source:       decision.Source,
		Reason:       ReasonAccepted,
		ChargedUnits: units,
	}
	g.reservations[key] = &reservation{
		expiresAt: now.Add(time.Duration(DefaultRetransmitTTL) * time.Second),
		completed: true,
		response:  cloneResponse(response),
	}
	stats := g.stats[req.NAS]
	stats.Accepted++
	stats.ChargedUnits += units
	g.stats[req.NAS] = stats
	return cloneResponse(response), nil
}

// Reserve atomically claims a request key for ttl seconds.
func (g *RadiusRequestGuard) Reserve(id string, ttl int64) error {
	if strings.TrimSpace(id) == "" || ttl <= 0 || ttl > maxTTLSeconds() {
		return ErrInvalidReservation
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	now := g.nowLocked()
	if existing, ok := g.reservations[id]; ok && now.Before(existing.expiresAt) {
		return ErrDuplicateRequest
	}
	g.reservations[id] = &reservation{expiresAt: now.Add(time.Duration(ttl) * time.Second)}
	return nil
}

// Complete stores the first reply of a reserved request key.
func (g *RadiusRequestGuard) Complete(id string, resp Response) error {
	if strings.TrimSpace(id) == "" {
		return ErrInvalidReservation
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	now := g.nowLocked()
	existing, ok := g.reservations[id]
	if !ok || !now.Before(existing.expiresAt) || existing.completed {
		if ok && !now.Before(existing.expiresAt) {
			delete(g.reservations, id)
		}
		return ErrUnknownRequest
	}
	existing.completed = true
	existing.response = cloneResponse(resp)
	return nil
}

// LoopState extracts the Proxy-State chain and reports its depth.
func (g *RadiusRequestGuard) LoopState(req Request) (LoopInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	return g.loopStateLocked(req)
}

// SetProxyPolicy replaces the proxy chain limits.
func (g *RadiusRequestGuard) SetProxyPolicy(policy ProxyPolicy) error {
	if policy.MaxHops <= 0 {
		return ErrInvalidProxyPolicy
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	g.policy = policy
	return nil
}

// ProxyPolicy returns the current proxy chain limits.
func (g *RadiusRequestGuard) ProxyPolicy() ProxyPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	return g.policy
}

// Stats returns the counters of one registered NAS.
func (g *RadiusRequestGuard) Stats(nasID string) (Statistics, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	if _, ok := g.clients[nasID]; !ok {
		return Statistics{}, ErrUnknownClient
	}
	return g.stats[nasID], nil
}

type snapshotDocument struct {
	Magic        string                `json:"magic"`
	Version      int                   `json:"version"`
	Clients      []snapshotClient      `json:"clients"`
	Reservations []snapshotReservation `json:"reservations"`
	Policy       ProxyPolicy           `json:"policy"`
	Stats        []snapshotStats       `json:"stats"`
}

type snapshotClient struct {
	NAS     string        `json:"nas"`
	Secret  string        `json:"secret"`
	Options ClientOptions `json:"options"`
}

type snapshotReservation struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	Completed bool      `json:"completed"`
	Response  Response  `json:"response"`
}

type snapshotStats struct {
	NAS        string     `json:"nas"`
	Statistics Statistics `json:"statistics"`
}

// Snapshot serialises clients, reservations, replies, policy and counters.
func (g *RadiusRequestGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	doc := snapshotDocument{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Policy:  g.policy,
		Clients: make([]snapshotClient, 0, len(g.clients)),
		Stats:   make([]snapshotStats, 0, len(g.stats)),
	}
	nasIDs := make([]string, 0, len(g.clients))
	for nasID := range g.clients {
		nasIDs = append(nasIDs, nasID)
	}
	sort.Strings(nasIDs)
	for _, nasID := range nasIDs {
		client := g.clients[nasID]
		doc.Clients = append(doc.Clients, snapshotClient{
			NAS:     nasID,
			Secret:  client.secret,
			Options: client.opts,
		})
		doc.Stats = append(doc.Stats, snapshotStats{
			NAS:        nasID,
			Statistics: g.stats[nasID],
		})
	}

	ids := make([]string, 0, len(g.reservations))
	for id := range g.reservations {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := g.reservations[id]
		doc.Reservations = append(doc.Reservations, snapshotReservation{
			ID:        id,
			ExpiresAt: entry.expiresAt,
			Completed: entry.completed,
			Response:  cloneResponse(entry.response),
		})
	}

	payload, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, len(snapshotMagic)+len(sum)+len(payload))
	out = append(out, []byte(snapshotMagic)...)
	out = append(out, sum[:]...)
	out = append(out, payload...)
	return out, nil
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *RadiusRequestGuard) Restore(data []byte) error {
	doc, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	clients := make(map[string]clientRecord, len(doc.Clients))
	for _, client := range doc.Clients {
		if strings.TrimSpace(client.NAS) == "" || strings.TrimSpace(client.Secret) == "" || client.Options.UnitsPerRequest < 0 {
			return ErrBadSnapshot
		}
		if _, exists := clients[client.NAS]; exists {
			return ErrBadSnapshot
		}
		options := client.Options
		if options.UnitsPerRequest == 0 {
			options.UnitsPerRequest = DefaultUnitsPerRequest
		}
		clients[client.NAS] = clientRecord{secret: client.Secret, opts: options}
	}

	stats := make(map[string]Statistics, len(doc.Stats))
	for _, item := range doc.Stats {
		if _, exists := clients[item.NAS]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := stats[item.NAS]; exists {
			return ErrBadSnapshot
		}
		if item.Statistics.Accepted < 0 || item.Statistics.Rejected < 0 || item.Statistics.Retransmitted < 0 || item.Statistics.ChargedUnits < 0 {
			return ErrBadSnapshot
		}
		stats[item.NAS] = item.Statistics
	}
	for nasID := range clients {
		if _, exists := stats[nasID]; !exists {
			stats[nasID] = Statistics{}
		}
	}

	reservations := make(map[string]*reservation, len(doc.Reservations))
	for _, entry := range doc.Reservations {
		if strings.TrimSpace(entry.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := reservations[entry.ID]; exists {
			return ErrBadSnapshot
		}
		reservations[entry.ID] = &reservation{
			expiresAt: entry.ExpiresAt,
			completed: entry.Completed,
			response:  cloneResponse(entry.Response),
		}
	}
	if doc.Policy.MaxHops <= 0 {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.clients = clients
	g.reservations = reservations
	g.policy = doc.Policy
	g.stats = stats
	return nil
}

func (g *RadiusRequestGuard) ensureLocked() {
	if g.clients == nil {
		g.clients = make(map[string]clientRecord)
	}
	if g.reservations == nil {
		g.reservations = make(map[string]*reservation)
	}
	if g.stats == nil {
		g.stats = make(map[string]Statistics)
	}
	if g.policy.MaxHops <= 0 {
		g.policy.MaxHops = DefaultMaxProxyHops
	}
}

func (g *RadiusRequestGuard) nowLocked() time.Time {
	if g.clockSet {
		return g.clock
	}
	return time.Now()
}

func (g *RadiusRequestGuard) rejectLocked(nasID string) {
	stats := g.stats[nasID]
	stats.Rejected++
	g.stats[nasID] = stats
}

func (g *RadiusRequestGuard) verifyLocked(req Request, client clientRecord) (Decision, error) {
	if strings.TrimSpace(req.Source) == "" {
		return Decision{}, ErrInvalidRequest
	}

	attributes, err := encodeAttributes(req.Attributes, false)
	if err != nil {
		return Decision{}, err
	}
	if !verifyRequestAuthenticator(req, client.secret, attributes) {
		return Decision{}, ErrBadAuthenticator
	}
	if err := verifyMessageAuthenticator(req, client.secret, client.opts.RequireMessageAuthenticator); err != nil {
		return Decision{}, err
	}

	checks := []string{"request-authenticator"}
	if hasAttribute(req.Attributes, AttributeMessageAuthenticator) {
		checks = append(checks, "message-authenticator")
	}
	return Decision{
		Allowed:    true,
		NAS:        req.NAS,
		Source:     req.Source,
		Identifier: req.Identifier,
		Reason:     ReasonAccepted,
		Checks:     checks,
	}, nil
}

func (g *RadiusRequestGuard) loopStateLocked(req Request) (LoopInfo, error) {
	maxHops := g.policy.MaxHops
	if maxHops <= 0 {
		maxHops = DefaultMaxProxyHops
	}
	info := LoopInfo{MaxHops: maxHops}
	seen := make(map[string]struct{})
	duplicate := false
	for _, attribute := range req.Attributes {
		if attribute.Type != AttributeProxyState {
			continue
		}
		state := string(attribute.Value)
		info.States = append(info.States, state)
		if _, exists := seen[state]; exists {
			duplicate = true
		} else {
			seen[state] = struct{}{}
		}
	}
	info.Depth = len(info.States)
	if duplicate || info.Depth > maxHops {
		return info, ErrProxyLoop
	}
	return info, nil
}

func encodeAttributes(attributes []Attribute, zeroMessageAuthenticator bool) ([]byte, error) {
	body := make([]byte, 0, len(attributes)*4)
	for _, attribute := range attributes {
		if attribute.Type < 0 || attribute.Type > 255 || len(attribute.Value) > 253 {
			return nil, ErrInvalidRequest
		}
		body = append(body, byte(attribute.Type), byte(len(attribute.Value)+2))
		if zeroMessageAuthenticator && attribute.Type == AttributeMessageAuthenticator {
			body = append(body, make([]byte, len(attribute.Value))...)
		} else {
			body = append(body, attribute.Value...)
		}
	}
	if len(body) > math.MaxUint16-20 {
		return nil, ErrInvalidRequest
	}
	return body, nil
}

func verifyRequestAuthenticator(req Request, secret string, attributes []byte) bool {
	packet := make([]byte, 20+len(attributes))
	packet[0] = CodeAccessRequest
	packet[1] = req.Identifier
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[20:], attributes)

	expected := md5Packet(packet, secret)
	if hmac.Equal(expected, req.Authenticator[:]) {
		return true
	}

	if !hasAttribute(req.Attributes, AttributeMessageAuthenticator) {
		return false
	}
	zeroed, err := encodeAttributes(req.Attributes, true)
	if err != nil {
		return false
	}
	packet = make([]byte, 20+len(zeroed))
	packet[0] = CodeAccessRequest
	packet[1] = req.Identifier
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[20:], zeroed)
	expected = md5Packet(packet, secret)
	return hmac.Equal(expected, req.Authenticator[:])
}

func md5Packet(packet []byte, secret string) []byte {
	hash := md5.New()
	hash.Write(packet)
	hash.Write([]byte(secret))
	return hash.Sum(nil)
}

func verifyMessageAuthenticator(req Request, secret string, required bool) error {
	found := false
	for _, attribute := range req.Attributes {
		if attribute.Type != AttributeMessageAuthenticator {
			continue
		}
		if found || len(attribute.Value) != 16 {
			return ErrBadMessageAuthenticator
		}
		found = true
	}
	if !found {
		if required {
			return ErrMissingMessageAuthenticator
		}
		return nil
	}

	zeroed, err := encodeAttributes(req.Attributes, true)
	if err != nil {
		return err
	}
	packet := make([]byte, 20+len(zeroed))
	packet[0] = CodeAccessRequest
	packet[1] = req.Identifier
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[4:20], req.Authenticator[:])
	copy(packet[20:], zeroed)

	mac := hmac.New(md5.New, []byte(secret))
	mac.Write(packet)
	expected := mac.Sum(nil)
	for _, attribute := range req.Attributes {
		if attribute.Type == AttributeMessageAuthenticator {
			if !hmac.Equal(expected, attribute.Value) {
				return ErrBadMessageAuthenticator
			}
			break
		}
	}
	return nil
}

func hasAttribute(attributes []Attribute, attributeType int) bool {
	for _, attribute := range attributes {
		if attribute.Type == attributeType {
			return true
		}
	}
	return false
}

func requestReservationKey(nasID string, source string, identifier uint8) string {
	var builder strings.Builder
	builder.WriteString("handle|")
	builder.WriteString(strconv.Itoa(len(nasID)))
	builder.WriteByte(':')
	builder.WriteString(nasID)
	builder.WriteByte('|')
	builder.WriteString(strconv.Itoa(len(source)))
	builder.WriteByte(':')
	builder.WriteString(source)
	builder.WriteByte('|')
	builder.WriteString(strconv.Itoa(int(identifier)))
	return builder.String()
}

func cloneResponse(response Response) Response {
	cloned := response
	if response.Attributes != nil {
		cloned.Attributes = make([]Attribute, len(response.Attributes))
		for index, attribute := range response.Attributes {
			cloned.Attributes[index] = Attribute{
				Type:  attribute.Type,
				Value: append([]byte(nil), attribute.Value...),
			}
		}
	}
	return cloned
}

func decodeSnapshot(data []byte) (*snapshotDocument, error) {
	if len(data) < len(snapshotMagic)+snapshotSumLen {
		return nil, ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	checksum := data[len(snapshotMagic) : len(snapshotMagic)+snapshotSumLen]
	payload := data[len(snapshotMagic)+snapshotSumLen:]
	sum := sha256.Sum256(payload)
	if !hmac.Equal(checksum, sum[:]) {
		return nil, ErrBadSnapshot
	}

	var doc snapshotDocument
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil, ErrBadSnapshot
	}
	if doc.Magic != snapshotMagic || doc.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	return &doc, nil
}

func maxTTLSeconds() int64 {
	return math.MaxInt64 / int64(time.Second)
}
