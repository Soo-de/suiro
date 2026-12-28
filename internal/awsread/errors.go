package awsread

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/smithy-go"
)

// Errors a read reports; match them with errors.Is. Their text and the text
// wrapped around them never carry AWS's own words.
var (
	// ErrAccessDenied is wrapped with the missing permissions, sorted.
	ErrAccessDenied = errors.New("awsread: AWS denied access")
	ErrCredentials  = errors.New("awsread: the AWS credentials are missing or were not accepted")
	// ErrThrottled is wrapped with the action AWS kept throttling.
	ErrThrottled = errors.New("awsread: AWS throttled the read")
	// ErrReadTimeout: one read outlasted Config.ReadTimeout.
	ErrReadTimeout     = errors.New("awsread: read timed out")
	ErrVPCNotFound     = errors.New("awsread: the VPC was not found in this region and account")
	ErrClusterNotFound = errors.New("awsread: the EKS cluster was not found in this region and account")
	// ErrClusterOutsideVPC: the source's cluster exists but not in its VPC.
	ErrClusterOutsideVPC = errors.New("awsread: the EKS cluster belongs to another VPC")
)

// deniedError says which permission one call lacked. A pass collects them and
// reports them together, see accessError.
type deniedError struct{ action string }

func (e *deniedError) Error() string { return accessError([]string{e.action}).Error() }

func (e *deniedError) Unwrap() error { return ErrAccessDenied }

// accessError is ErrAccessDenied naming actions, sorted and without repeats.
func accessError(actions []string) error {
	actions = slices.Compact(slices.Sorted(slices.Values(actions)))
	return fmt.Errorf("%w: missing permission %s", ErrAccessDenied, strings.Join(actions, ", "))
}

// errorCode is the shape of an AWS error code that is safe to repeat: it can
// hold neither an account number nor an ARN.
var errorCode = regexp.MustCompile(`^[A-Za-z][A-Za-z.]{0,63}$`)

// callError puts the failure of one call of action, an IAM action, into our
// own words. err is never wrapped: it may carry AWS's message.
func callError(action string, err error) error {
	if errors.Is(err, ErrCredentials) {
		return ErrCredentials
	}
	var api smithy.APIError
	if !errors.As(err, &api) {
		return fmt.Errorf("awsread: %s got no usable answer from AWS (check the network and the region)", action)
	}
	switch api.ErrorCode() {
	case "UnauthorizedOperation", "AccessDenied", "AccessDeniedException", "NotAuthorized":
		return &deniedError{action}
	case "AuthFailure", "UnrecognizedClientException", "InvalidClientTokenId", "ExpiredToken",
		"ExpiredTokenException", "InvalidToken", "SignatureDoesNotMatch", "IncompleteSignature":
		return ErrCredentials
	}
	if retry.IsErrorThrottles(retry.DefaultThrottles).IsErrorThrottle(err) == aws.TrueTernary {
		return fmt.Errorf("%w: %s", ErrThrottled, action)
	}
	if code := api.ErrorCode(); errorCode.MatchString(code) {
		return fmt.Errorf("awsread: %s failed: %s", action, code)
	}
	return fmt.Errorf("awsread: %s failed", action)
}
