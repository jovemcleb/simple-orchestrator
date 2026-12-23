//go:build !windows

package antigravity

import "context"

func ideLanguageServers(ctx context.Context) []ideEndpoint { return nil }
