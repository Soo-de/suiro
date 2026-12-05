package rpc

import (
	"math"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

// numberToProto sends a number outside int32 as -1, which no pull request
// number or contract version has, rather than wrapping it.
func numberToProto(n int) int32 {
	if n < math.MinInt32 || n > math.MaxInt32 {
		return -1
	}
	return int32(n) //nolint:gosec // range checked above
}

// timeToProto sends the zero time as an unset field.
func timeToProto(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// timeFromProto reads an unset field as the zero time and any other as UTC.
func timeFromProto(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.AsTime()
}

func copyStrings(in []string) []string {
	return convertAll(in, func(s string) string { return s })
}

func sourceKindToProto(k model.SourceKind) suirov1.SourceKind {
	switch k {
	case model.SourceGit:
		return suirov1.SourceKind_SOURCE_KIND_GIT
	case model.SourceAWS:
		return suirov1.SourceKind_SOURCE_KIND_AWS
	case model.SourceCluster:
		return suirov1.SourceKind_SOURCE_KIND_CLUSTER
	default:
		return suirov1.SourceKind_SOURCE_KIND_UNSPECIFIED
	}
}

func sourceKindFromProto(k suirov1.SourceKind) model.SourceKind {
	switch k {
	case suirov1.SourceKind_SOURCE_KIND_GIT:
		return model.SourceGit
	case suirov1.SourceKind_SOURCE_KIND_AWS:
		return model.SourceAWS
	case suirov1.SourceKind_SOURCE_KIND_CLUSTER:
		return model.SourceCluster
	default:
		return model.SourceKind("")
	}
}

func sourceStateToProto(s model.SourceState) suirov1.SourceState {
	switch s {
	case model.SourceConnecting:
		return suirov1.SourceState_SOURCE_STATE_CONNECTING
	case model.SourceConnected:
		return suirov1.SourceState_SOURCE_STATE_CONNECTED
	case model.SourceAccessError:
		return suirov1.SourceState_SOURCE_STATE_ACCESS_ERROR
	case model.SourceReadError:
		return suirov1.SourceState_SOURCE_STATE_READ_ERROR
	default:
		return suirov1.SourceState_SOURCE_STATE_UNSPECIFIED
	}
}

func sourceStateFromProto(s suirov1.SourceState) model.SourceState {
	switch s {
	case suirov1.SourceState_SOURCE_STATE_CONNECTING:
		return model.SourceConnecting
	case suirov1.SourceState_SOURCE_STATE_CONNECTED:
		return model.SourceConnected
	case suirov1.SourceState_SOURCE_STATE_ACCESS_ERROR:
		return model.SourceAccessError
	case suirov1.SourceState_SOURCE_STATE_READ_ERROR:
		return model.SourceReadError
	default:
		return model.SourceState("")
	}
}

// sourceToProto leaves Owner out: collectors do not need it.
func sourceToProto(s model.Source) *suirov1.Source {
	out := &suirov1.Source{
		Id:          string(s.ID),
		Kind:        sourceKindToProto(s.Kind),
		Environment: s.Environment,
		KeptTagKeys: s.KeptTagKeys,
	}
	if g := s.Git; g != nil {
		out.Git = &suirov1.GitSource{
			RepoUrl:        g.RepoURL,
			Path:           g.Path,
			TargetRevision: g.TargetRevision,
			Render:         renderKindToProto(g.Render),
			Helm:           helmToProto(g.Helm),
			Namespace:      g.Namespace,
		}
	}
	if a := s.AWS; a != nil {
		out.Aws = &suirov1.AwsSource{Region: a.Region, VpcId: a.VPCID, ClusterName: a.ClusterName}
	}
	if s.Cluster != nil {
		out.Cluster = &suirov1.ClusterSource{}
	}
	return out
}

func sourceFromProto(s *suirov1.Source) model.Source {
	out := model.Source{
		ID:          model.SourceID(s.GetId()),
		Kind:        sourceKindFromProto(s.GetKind()),
		Environment: s.GetEnvironment(),
		KeptTagKeys: copyStrings(s.GetKeptTagKeys()),
	}
	if g := s.GetGit(); g != nil {
		out.Git = &model.GitSource{
			RepoURL:        g.GetRepoUrl(),
			Path:           g.GetPath(),
			TargetRevision: g.GetTargetRevision(),
			Render:         renderKindFromProto(g.GetRender()),
			Helm:           helmFromProto(g.GetHelm()),
			Namespace:      g.GetNamespace(),
		}
	}
	if a := s.GetAws(); a != nil {
		out.AWS = &model.AWSSource{Region: a.GetRegion(), VPCID: a.GetVpcId(), ClusterName: a.GetClusterName()}
	}
	if s.GetCluster() != nil {
		out.Cluster = &model.ClusterSource{}
	}
	return out
}

func pullRequestToProto(p *model.PullRequest) *suirov1.PullRequest {
	if p == nil {
		return nil
	}
	return &suirov1.PullRequest{
		RepoUrl:      p.RepoURL,
		Number:       numberToProto(p.Number),
		HeadSha:      p.HeadSHA,
		MergeSha:     p.MergeSHA,
		TargetBranch: p.TargetBranch,
	}
}

func pullRequestFromProto(p *suirov1.PullRequest) *model.PullRequest {
	if p == nil {
		return nil
	}
	return &model.PullRequest{
		RepoURL:      p.GetRepoUrl(),
		Number:       int(p.GetNumber()),
		HeadSHA:      p.GetHeadSha(),
		MergeSHA:     p.GetMergeSha(),
		TargetBranch: p.GetTargetBranch(),
	}
}

func readKeyToProto(k model.ReadKey) *suirov1.ReadKey {
	return &suirov1.ReadKey{SourceId: string(k.Source), PullRequest: numberToProto(k.PullRequest)}
}

// readKeyFromProto reads a missing key as the zero key.
func readKeyFromProto(k *suirov1.ReadKey) model.ReadKey {
	return model.ReadKey{Source: model.SourceID(k.GetSourceId()), PullRequest: int(k.GetPullRequest())}
}

func readVersionToProto(r model.ReadVersion) *suirov1.ReadVersion {
	return &suirov1.ReadVersion{
		PullRequest: pullRequestToProto(r.PullRequest),
		Revision:    r.Revision,
		Digest:      string(r.Digest),
		CompletedAt: timeToProto(r.CompletedAt),
	}
}

func readVersionFromProto(r *suirov1.ReadVersion) model.ReadVersion {
	return model.ReadVersion{
		PullRequest: pullRequestFromProto(r.GetPullRequest()),
		Revision:    r.GetRevision(),
		Digest:      model.Digest(r.GetDigest()),
		CompletedAt: timeFromProto(r.GetCompletedAt()),
	}
}

// statusToProto replaces invalid UTF-8 in Message with U+FFFD: statuses carry
// no digest, and one bad message must not end a stream whose first batch
// holds every source.
func statusToProto(s model.SourceStatus) *suirov1.SourceStatus {
	return &suirov1.SourceStatus{
		SourceId:         string(s.Source),
		State:            sourceStateToProto(s.State),
		Reason:           string(s.Reason),
		Message:          strings.ToValidUTF8(s.Message, "�"),
		LastCompleteRead: timeToProto(s.LastCompleteRead),
		Reads:            convertAll(s.Reads, readVersionToProto),
	}
}

func statusFromProto(s *suirov1.SourceStatus) model.SourceStatus {
	return model.SourceStatus{
		Source:           model.SourceID(s.GetSourceId()),
		State:            sourceStateFromProto(s.GetState()),
		Reason:           model.ReasonCode(s.GetReason()),
		Message:          s.GetMessage(),
		LastCompleteRead: timeFromProto(s.GetLastCompleteRead()),
		Reads:            convertAll(s.GetReads(), readVersionFromProto),
	}
}

// snapshotToProto never alters content: the digest covers it.
func snapshotToProto(s model.Snapshot) *suirov1.Snapshot {
	return &suirov1.Snapshot{
		Key:             readKeyToProto(s.Key),
		PullRequest:     pullRequestToProto(s.PullRequest),
		Revision:        s.Revision,
		ContractVersion: numberToProto(s.ContractVersion),
		Digest:          string(s.Digest),
		ReadStartedAt:   timeToProto(s.ReadStartedAt),
		ReadFinishedAt:  timeToProto(s.ReadFinishedAt),
		Objects:         convertAll(s.Objects, objectToProto),
		Problems:        convertAll(s.Problems, problemToProto),
	}
}

// snapshotFromProto reads a missing snapshot as the zero snapshot.
func snapshotFromProto(s *suirov1.Snapshot) model.Snapshot {
	if s == nil {
		return model.Snapshot{}
	}
	return model.Snapshot{
		Key:             readKeyFromProto(s.GetKey()),
		PullRequest:     pullRequestFromProto(s.GetPullRequest()),
		Revision:        s.GetRevision(),
		ContractVersion: int(s.GetContractVersion()),
		Digest:          model.Digest(s.GetDigest()),
		ReadStartedAt:   timeFromProto(s.GetReadStartedAt()),
		ReadFinishedAt:  timeFromProto(s.GetReadFinishedAt()),
		Objects:         convertAll(s.GetObjects(), objectFromProto),
		Problems:        convertAll(s.GetProblems(), problemFromProto),
	}
}
