package main

import (
	"context"
	"net/http"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"
	"finplan/internal/web"
)

func hosted(ctx context.Context, c config.Auth, store *storage.Store, report func(string, ...any)) (http.Handler, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, err := web.Google(ctx, c.ClientID, c.Secret, c.Origin.String()+web.Callback)
	if err != nil {
		return nil, err
	}
	if len(c.MCP) > 0 {
		return web.HostedMCP(ctx, store, *c.Origin, c.TTL, provider, c.LoginProxy, report, c.MCP)
	}
	return web.HostedWithProxy(store, *c.Origin, c.TTL, provider, c.LoginProxy, report), nil
}
