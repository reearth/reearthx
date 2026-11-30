package authserver

import (
	"net/http"
	"net/url"

	"github.com/labstack/echo/v4"
)

func LogoutHandler(webURL *url.URL) echo.HandlerFunc {
	return func(ec echo.Context) error {
		return ec.Redirect(http.StatusTemporaryRedirect, logoutRedirect(webURL, ec.QueryParam("returnTo")))
	}
}

func logoutRedirect(webURL *url.URL, returnTo string) string {
	u, err := url.Parse(returnTo)
	if err != nil || u.User != nil || u.Scheme != webURL.Scheme || u.Host != webURL.Host {
		return webURL.String()
	}
	return u.String()
}
