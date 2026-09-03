package main

import (
	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
)

func registerPublicContentRoutes(e *echo.Echo) {
	for _, page := range templates.PublicContentPages() {
		page := page
		e.GET(page.Path, func(c echo.Context) error {
			c.Response().Header().Set(echo.HeaderContentType, echo.MIMETextHTMLCharsetUTF8)
			return templates.PublicContentPage(page).Render(c.Request().Context(), c.Response())
		})
	}
}
