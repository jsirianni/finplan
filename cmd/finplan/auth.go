package main

import (
	"context"
	"net/http"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"
	"finplan/internal/web"
)

func hosted(ctx context.Context, c config.Auth, store *storage.Store) (http.Handler, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, err := web.Google(ctx, c.ClientID, c.Secret, c.Origin.String()+web.Callback)
	if err != nil {
		return nil, err
	}
	return web.HostedWithProxy(store, *c.Origin, c.TTL, provider, c.LoginProxy), nil
}
