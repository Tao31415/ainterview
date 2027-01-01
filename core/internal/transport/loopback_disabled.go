//go:build !baseline || !loopback

package transport

import "context"

type baselineInput struct{}
type baselineStream struct{}

func (*baselineStream) beforeAppend()                                       {}
func (*baselineStream) onset()                                              {}
func (*baselineStream) bind(*baselineInput, *baselineStream)                {}
func (baselineInput) context(ctx context.Context, _ uint32) context.Context { return ctx }

func (*baselineStream) endpoint(in baselineInput) { in.mark("endpoint", 0) }
