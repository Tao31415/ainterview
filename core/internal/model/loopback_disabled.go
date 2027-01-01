//go:build !baseline || !loopback

package model

import (
	"context"

	"github.com/openai/openai-go/option"
)

func loopbackOptions(context.Context) []option.RequestOption { return nil }
