package delivery

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/aliwert/relay-forge/internal/outbound"
	"github.com/aliwert/relay-forge/internal/signing"
)

type Decrypter interface {
	Decrypt(ciphertext []byte) (string, error)
}

type Signer interface {
	Sign(secret string, timestamp time.Time, body []byte) string
}

type Sender interface {
	Send(ctx context.Context, rawURL string, body []byte, headers http.Header) (outbound.Result, error)
}

type Finalizer interface {
	Finalize(ctx context.Context, tenantID, deliveryID, leaseToken string, attemptNumber int, outcome Outcome) error
}

type Executor struct {
	decrypter Decrypter
	signer    Signer
	sender    Sender
	finalizer Finalizer
	now       func() time.Time
}

func NewExecutor(decrypter Decrypter, signer Signer, sender Sender, finalizer Finalizer) *Executor {
	return &Executor{decrypter: decrypter, signer: signer, sender: sender, finalizer: finalizer, now: time.Now}
}

func (e *Executor) Process(ctx context.Context, claim Claim) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	secret, err := e.decrypter.Decrypt(claim.SigningSecretCiphertext)
	if err != nil {
		return fmt.Errorf("decrypt signing secret: %w", err)
	}

	timestamp := e.now().UTC()
	headers := http.Header{}
	headers.Set(signing.TimestampHeader, strconv.FormatInt(timestamp.Unix(), 10))
	headers.Set(signing.SignatureHeader, e.signer.Sign(secret, timestamp, claim.Payload))
	headers.Set(signing.EventIDHeader, claim.EventID)
	headers.Set(signing.DeliveryIDHeader, claim.DeliveryID)
	headers.Set(signing.SecretVersionHeader, strconv.Itoa(claim.SigningSecretVersion))

	result, err := e.sender.Send(ctx, claim.EndpointURL, claim.Payload, headers)
	if err != nil {
		return fmt.Errorf("send webhook: %w", err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	outcome := Classify(result)
	outcome.SecretVersion = claim.SigningSecretVersion
	if err := e.finalizer.Finalize(ctx, claim.TenantID, claim.DeliveryID, claim.LeaseToken, claim.AttemptNumber, outcome); err != nil {
		return fmt.Errorf("finalize attempt: %w", err)
	}
	return nil
}
