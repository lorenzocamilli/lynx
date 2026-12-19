package sender

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/oklog/ulid"

	"github.com/lorenzocamilli/lynx/pkg/filter"
	"github.com/lorenzocamilli/lynx/pkg/limits"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/scope"
)

// ulidEntropy is the entropy source for ULIDs. crypto/rand.Reader is safe for
// concurrent use; a shared *math/rand.Rand is not.
var ulidEntropy = rand.Reader

var defaultHTTPClient = &http.Client{
	Transport: &HTTPTransport{},
	Timeout:   30 * time.Second,
}

var (
	ErrProjectIDMustBeSet = errors.New("sender: project ID must be set")
	ErrRequestNotFound    = errors.New("sender: request not found")
)

type Service struct {
	mu              sync.RWMutex
	projectMu       *sync.RWMutex
	activeProjectID ulid.ULID
	findReqsFilter  FindRequestsFilter
	scope           *scope.Scope
	repo            Repository
	reqLogSvc       *reqlog.Service
	interceptSvc    *intercept.Service
	httpClient      *http.Client
}

type FindRequestsFilter struct {
	ProjectID   ulid.ULID
	OnlyInScope bool
	SearchExpr  filter.Expression
	Limit       int
	Offset      int
}

type Config struct {
	Scope            *scope.Scope
	Repository       Repository
	ReqLogService    *reqlog.Service
	InterceptService *intercept.Service
	HTTPClient       *http.Client
}

type SendError struct {
	err error
}

func NewService(cfg Config) *Service {
	svc := &Service{
		projectMu:    &sync.RWMutex{},
		repo:         cfg.Repository,
		reqLogSvc:    cfg.ReqLogService,
		interceptSvc: cfg.InterceptService,
		httpClient:   defaultHTTPClient,
		scope:        cfg.Scope,
	}

	if cfg.HTTPClient != nil {
		svc.httpClient = cfg.HTTPClient
	}

	return svc
}

type Request struct {
	ID                 ulid.ULID
	ProjectID          ulid.ULID
	SourceRequestLogID ulid.ULID

	URL    *url.URL
	Method string
	Proto  string
	Header http.Header
	Body   []byte

	Response *reqlog.ResponseLog
}

// SetProjectStateMutex binds state snapshots to the project coordinator.
// It must be called during setup, before any concurrent service use. Setters
// use mu only: the coordinator already holds projectMu while applying updates.
func (svc *Service) SetProjectStateMutex(mu *sync.RWMutex) {
	svc.projectMu = mu
}

type projectState struct {
	id     ulid.ULID
	filter FindRequestsFilter
	scope  *scope.Scope
}

func (svc *Service) projectState() projectState {
	svc.projectMu.RLock()
	defer svc.projectMu.RUnlock()
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return projectState{svc.activeProjectID, svc.findReqsFilter, svc.scope.Snapshot()}
}

func (svc *Service) FindRequestByID(ctx context.Context, id ulid.ULID) (Request, error) {
	req, err := svc.repo.FindSenderRequestByID(ctx, svc.projectState().id, id)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to find request: %w", err)
	}

	return req, nil
}

func (svc *Service) FindRequests(ctx context.Context, limit, offset int) ([]Request, error) {
	state := svc.projectState()
	filter := state.filter
	pageSize, err := limits.Page(limit, offset)
	if err != nil {
		return nil, err
	}
	filter.Limit = pageSize
	filter.Offset = offset
	return svc.repo.FindSenderRequests(ctx, filter, state.scope)
}

func (svc *Service) CreateOrUpdateRequest(ctx context.Context, req Request) (Request, error) {
	if len(req.Body) > limits.BodyBytes {
		return Request{}, limits.ErrBodyTooLarge
	}
	projectID := svc.projectState().id
	if projectID.Compare(ulid.ULID{}) == 0 {
		return Request{}, ErrProjectIDMustBeSet
	}

	if req.ID.Compare(ulid.ULID{}) == 0 {
		req.ID = ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy)
	}

	req.ProjectID = projectID

	if req.Method == "" {
		req.Method = http.MethodGet
	}

	if req.Proto == "" {
		req.Proto = HTTPProto20
	}

	if !isValidProto(req.Proto) {
		return Request{}, fmt.Errorf("sender: unsupported HTTP protocol: %v", req.Proto)
	}

	err := svc.repo.StoreSenderRequest(ctx, req)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to store request: %w", err)
	}

	return req, nil
}

func (svc *Service) CloneFromRequestLog(ctx context.Context, reqLogID ulid.ULID) (Request, error) {
	projectID := svc.projectState().id
	if projectID.Compare(ulid.ULID{}) == 0 {
		return Request{}, ErrProjectIDMustBeSet
	}

	reqLog, err := svc.reqLogSvc.FindRequestLogByProjectID(ctx, projectID, reqLogID)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to find request log: %w", err)
	}

	if reqLog.BodyTruncated {
		return Request{}, errors.New("sender: cannot replay a truncated request capture; recapture the complete body")
	}
	if len(reqLog.Body) > limits.BodyBytes {
		return Request{}, limits.ErrBodyTooLarge
	}

	req := Request{
		ID:                 ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy),
		ProjectID:          projectID,
		SourceRequestLogID: reqLogID,
		Method:             reqLog.Method,
		URL:                reqLog.URL,
		Proto:              HTTPProto20, // Attempt HTTP/2.
		Header:             reqLog.Header,
		Body:               reqLog.Body,
	}

	err = svc.repo.StoreSenderRequest(ctx, req)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to store request: %w", err)
	}

	return req, nil
}

// CloneFromInterceptedRequest copies a complete pending snapshot into the
// project active at operation start. It neither forwards nor drops that item,
// and does not invent a source log ID for a log that may not exist yet.
func (svc *Service) CloneFromInterceptedRequest(ctx context.Context, id ulid.ULID) (Request, error) {
	projectID := svc.projectState().id
	if projectID == (ulid.ULID{}) {
		return Request{}, ErrProjectIDMustBeSet
	}
	if svc.interceptSvc == nil {
		return Request{}, errors.New("sender: interception service is unavailable")
	}
	snapshot, err := svc.interceptSvc.RequestForReplay(id)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to find pending request: %w", err)
	}
	var body []byte
	if snapshot.Body != nil {
		defer snapshot.Body.Close()
		body, err = limits.ReadBody(snapshot.Body)
		if err != nil {
			return Request{}, fmt.Errorf("sender: failed to read pending request: %w", err)
		}
	}
	req := Request{
		ID:        ulid.MustNew(ulid.Timestamp(time.Now()), ulidEntropy),
		ProjectID: projectID,
		URL:       snapshot.URL,
		Method:    snapshot.Method,
		Proto:     HTTPProto20, // Match log cloning: attempt HTTP/2.
		Header:    snapshot.Header,
		Body:      body,
	}
	if err := svc.repo.StoreSenderRequest(ctx, req); err != nil {
		return Request{}, fmt.Errorf("sender: failed to store pending request copy: %w", err)
	}
	return req, nil
}

func (svc *Service) SetFindReqsFilter(filter FindRequestsFilter) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	filter.ProjectID = svc.activeProjectID
	svc.findReqsFilter = filter
}

func (svc *Service) FindReqsFilter() FindRequestsFilter {
	return svc.projectState().filter
}

func (svc *Service) SendRequest(ctx context.Context, id ulid.ULID) (Request, error) {
	req, err := svc.repo.FindSenderRequestByID(ctx, svc.projectState().id, id)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to find request: %w", err)
	}

	httpReq, err := parseHTTPRequest(ctx, req)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to parse HTTP request: %w", err)
	}

	resLog, err := svc.sendHTTPRequest(httpReq)
	if err != nil {
		return Request{}, fmt.Errorf("sender: could not send HTTP request: %w", err)
	}

	req.Response = &resLog

	err = svc.repo.StoreSenderRequest(ctx, req)
	if err != nil {
		return Request{}, fmt.Errorf("sender: failed to store sender response log: %w", err)
	}

	return req, nil
}

func parseHTTPRequest(ctx context.Context, req Request) (*http.Request, error) {
	if len(req.Body) > limits.BodyBytes {
		return nil, limits.ErrBodyTooLarge
	}
	ctx = context.WithValue(ctx, protoCtxKey{}, req.Proto)

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL.String(), bytes.NewReader(req.Body))
	if err != nil {
		return nil, fmt.Errorf("failed to construct HTTP request: %w", err)
	}

	if req.Header != nil {
		httpReq.Header = req.Header
	}

	return httpReq, nil
}

func (svc *Service) sendHTTPRequest(httpReq *http.Request) (reqlog.ResponseLog, error) {
	start := time.Now()

	res, err := svc.httpClient.Do(httpReq)
	if err != nil {
		return reqlog.ResponseLog{}, &SendError{err}
	}
	defer res.Body.Close()

	duration := time.Since(start)

	resLog, err := reqlog.ParseHTTPResponse(res)
	if err != nil {
		return reqlog.ResponseLog{}, fmt.Errorf("failed to parse http response: %w", err)
	}

	resLog.Duration = duration

	return resLog, err
}

func (svc *Service) SetActiveProjectID(id ulid.ULID) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.activeProjectID = id
	svc.findReqsFilter.ProjectID = id
}

func (svc *Service) DeleteRequests(ctx context.Context, projectID ulid.ULID) error {
	return svc.repo.DeleteSenderRequests(ctx, projectID)
}

func (svc *Service) DeleteRequest(ctx context.Context, id ulid.ULID) error {
	return svc.repo.DeleteSenderRequest(ctx, svc.projectState().id, id)
}

func (e SendError) Error() string {
	return fmt.Sprintf("failed to send HTTP request: %v", e.err)
}

func (e SendError) Unwrap() error {
	return e.err
}
