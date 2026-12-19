package review

import (
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

const (
	Blocking    = "blocking"
	NonBlocking = "non-blocking"
	Linting     = "linting"
	Pending     = "pending"
	Approved    = "approved"
	Released    = "released"
	Applied     = "applied"
	Denied      = "denied"
	Stale       = "stale"
	Cancelled   = "cancelled"
	Dismissed   = "dismissed"
	CheckFailed = "check_failed"
	ApplyFailed = "apply_failed"
	Open        = "open"
	Resolved    = "resolved"
)

type Session struct {
	ID               string           `json:"id"`
	Agent            string           `json:"agent"`
	Name             string           `json:"name"`
	NativeTitle      string           `json:"nativeTitle,omitempty"`
	ExplicitName     string           `json:"explicitName,omitempty"`
	Description      string           `json:"description,omitempty"`
	Mode             string           `json:"mode"`
	CreatedAt        time.Time        `json:"createdAt,omitzero"`
	Hidden           bool             `json:"hidden,omitempty"`
	Started          bool             `json:"started,omitempty"`
	QuestionActivity bool             `json:"questionActivity,omitempty"`
	Capabilities     []string         `json:"capabilities,omitempty"`
	Root             string           `json:"root,omitempty"`
	NativeID         string           `json:"nativeId,omitempty"`
	Credential       string           `json:"credential,omitempty"`
	Tasks            []Task           `json:"tasks,omitempty"`
	AgentReviewers   []ReviewerOption `json:"agentReviewers,omitempty"`
	EditQueue        *EditQueue       `json:"editQueue,omitempty"`
}

func (s Session) public() Session {
	s.Name = s.displayName()
	s.NativeTitle, s.ExplicitName = "", ""
	s.Credential, s.Root, s.NativeID = "", "", ""
	s.CreatedAt = time.Time{}
	s.Started = false
	s.QuestionActivity = false
	return s
}

type Registration struct {
	Agent        string   `json:"agent"`
	Name         string   `json:"name"`
	NativeTitle  *string  `json:"nativeTitle,omitempty"`
	Root         string   `json:"root"`
	NativeID     string   `json:"nativeId"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type SessionNameUpdate struct {
	Name  *string `json:"name,omitempty"`
	Clear bool    `json:"clear,omitempty"`
}

type SessionDescriptionUpdate struct {
	Description *string `json:"description,omitempty"`
	Clear       bool    `json:"clear,omitempty"`
}

type SessionModeUpdate struct {
	Mode string `json:"mode"`
}

type File struct {
	Path   string  `json:"path"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type Comment struct {
	Path    string `json:"path,omitempty"`
	Side    string `json:"side,omitempty"`
	Line    int    `json:"line,omitempty"`
	EndLine int    `json:"endLine,omitempty"`
	Body    string `json:"body"`
}

type Annotation struct {
	ID               string `json:"id"`
	Author           string `json:"author"`
	Username         string `json:"username,omitempty"`
	SourceURL        string `json:"sourceUrl,omitempty"`
	ThreadID         string `json:"threadId,omitempty"`
	OriginalLocation string `json:"originalLocation,omitempty"`
	Comment
}

type Finding struct {
	Linter   string `json:"linter"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Severity string `json:"severity,omitempty"`
	Message  string `json:"message"`
	Blocking bool   `json:"blocking"`
}

type Summary struct {
	ID                 string           `json:"id"`
	SessionID          string           `json:"sessionId"`
	WorkingDirectory   string           `json:"workingDirectory,omitempty"`
	Revision           string           `json:"revision"`
	Title              string           `json:"title"`
	Subagent           string           `json:"subagent,omitempty"`
	Kind               string           `json:"kind"`
	Status             string           `json:"status"`
	Detached           bool             `json:"detached,omitempty"`
	Check              string           `json:"check,omitempty"`
	CheckStage         string           `json:"checkStage,omitempty"`
	Reason             string           `json:"reason,omitempty"`
	Mode               string           `json:"mode"`
	DeliveryStatus     string           `json:"deliveryStatus,omitempty"`
	Handoff            string           `json:"handoff,omitempty"`
	UpdatedAt          time.Time        `json:"updatedAt"`
	PRGroup            *PRGroup         `json:"prGroup,omitempty"`
	AgentReviews       []ReviewerResult `json:"agentReviews,omitempty"`
	AgentReviewPending bool             `json:"agentReviewPending,omitempty"`
}

type Review struct {
	Summary
	Files           []File           `json:"files"`
	Markdown        string           `json:"markdown,omitempty"`
	Annotations     []Annotation     `json:"annotations"`
	HumanDrafts     []HumanDraftNote `json:"humanDrafts,omitempty"`
	Findings        []Finding        `json:"findings"`
	Questions       []QuestionPrompt `json:"questions,omitempty"`
	QuestionReplies []QuestionReply  `json:"questionReplies,omitempty"`
	AnswerStatus    string           `json:"answerStatus,omitempty"`
	Application     *Application     `json:"application,omitempty"`
	Scope           string           `json:"scope,omitempty"`
	PullRequest     *PullRequest     `json:"pullRequest,omitempty"`
	LocalChange     *LocalChange     `json:"localChange,omitempty"`
}

type PullRequest struct {
	URL               string `json:"url"`
	Head              string `json:"head"`
	MergeBase         string `json:"mergeBase"`
	Path              string `json:"path"`
	PreviousPath      string `json:"previousPath,omitempty"`
	Limitation        string `json:"limitation,omitempty"`
	DiscussionStatus  string `json:"discussionStatus,omitempty"`
	DiscussionOnly    bool   `json:"discussionOnly,omitempty"`
	FeedbackAllowed   bool   `json:"feedbackAllowed,omitempty"`
	DismissalRevision string `json:"dismissalRevision,omitempty"`
	ToolError         string `json:"toolError,omitempty"`
	SnapshotKey       string `json:"snapshotKey"`
	NavigationReady   bool   `json:"navigationReady,omitempty"`
	Private           bool   `json:"private,omitempty"`
	RepositoryID      int64  `json:"repositoryId"`
	Number            int    `json:"number"`
	Owner             string `json:"owner"`
	Repo              string `json:"repo"`

	PrivateHead *prsource.Ref `json:"privateHead,omitempty"`
}

// AdvisoryToolsResult contains advisory results for an immutable snapshot.
type AdvisoryToolsResult struct {
	NavigationReady bool
	Findings        []Finding
	Reason          string
}

type Proposal struct {
	queuedReviewID  string
	ReserveFeedback bool         `json:"reserveFeedback,omitempty"`
	DeferLint       bool         `json:"deferLint,omitempty"`
	NativeTurnID    string       `json:"nativeTurnId,omitempty"`
	NativePartial   bool         `json:"nativePartial,omitempty"`
	RequestID       string       `json:"requestId"`
	Title           string       `json:"title"`
	Subagent        string       `json:"subagent,omitempty"`
	Kind            string       `json:"kind"`
	URL             string       `json:"url,omitempty"`
	PayloadDigest   string       `json:"payloadDigest,omitempty"`
	NoteKey         string       `json:"noteKey,omitempty"`
	Scope           string       `json:"scope,omitempty"`
	Files           []File       `json:"files,omitempty"`
	Markdown        string       `json:"markdown,omitempty"`
	Comments        []Comment    `json:"comments,omitempty"`
	LocalChange     *LocalChange `json:"-"`
	nativeMembers   []nativeProposalMember
	heldMembers     []nativeProposalMember
	fromEditQueue   bool
}

type Decision struct {
	Revision string    `json:"revision"`
	Action   string    `json:"action"`
	Comments []Comment `json:"comments,omitempty"`
}

type Verdict struct {
	ID          string `json:"id"`
	Revision    string `json:"revision"`
	Status      string `json:"status"`
	Released    bool   `json:"released"`
	FeedbackID  string `json:"feedbackId,omitempty"`
	ApplyMember string `json:"applyMember,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Queued      bool   `json:"queued,omitempty"`
	QueuedEdits int    `json:"queuedEdits,omitempty"`
}

type EditQueue struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Edits     int       `json:"edits"`
	Files     int       `json:"files"`
	Paths     []string  `json:"paths,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type Delivery struct {
	ReservedUntil time.Time `json:"reservedUntil,omitzero"`
	ID            string    `json:"id"`
	SessionID     string    `json:"sessionId"`
	ReviewID      string    `json:"reviewId"`
	Event         string    `json:"event"`
	State         string    `json:"state"`
	Comments      []Comment `json:"comments,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	ClaimedAt     time.Time `json:"claimedAt,omitempty"`
	Attempt       int       `json:"attempt"`
	Rendered      string    `json:"-"`
}

type Feedback struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type Inbox struct {
	Sessions            []Session         `json:"sessions"`
	SessionAliases      map[string]string `json:"sessionAliases,omitempty"`
	Reviews             []Summary         `json:"reviews"`
	RecentActivityLimit int               `json:"recentActivityLimit"`
	ReviewSound         bool              `json:"reviewSound"`
	WrapLines           bool              `json:"wrapLines"`
	Theme               ThemeSettings     `json:"theme"`
}
