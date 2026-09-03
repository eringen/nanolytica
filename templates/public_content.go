package templates

import "github.com/a-h/templ"

const LiveDemoURL = "/public/7247837a-b94a-4a63-bb84-d199f11d3d5b"
const AIReportsDemoURL = LiveDemoURL + "?tab=reports"

type PublicPage struct {
	Path, Title, Description, Label string
	Content                         templ.Component
}

func PublicContentPages() []PublicPage {
	return []PublicPage{
		{"/vs/plausible", "Nanolytica vs Plausible", "Compare privacy, product insights, hosting and local AI in Nanolytica and Plausible.", "COMPARE", ComparisonContent("Plausible")},
		{"/vs/umami", "Nanolytica vs Umami", "Compare Nanolytica and Umami for product insights, privacy and AI-assisted analytics.", "COMPARE", ComparisonContent("Umami")},
		{"/local-ai-analytics", "Ask your analytics. Keep AI on your device.", "How browser-local AI turns aggregate analytics into reports and answers. Try it on a live public dashboard.", "LOCAL AI · ARTICLE & DEMO", LocalAIContent()},
		{"/privacy-architecture", "Privacy, explained from request to report.", "What Nanolytica collects, how identifiers work, where data is stored, and the limits of its privacy architecture.", "PRIVACY ARCHITECTURE", PrivacyArchitectureContent()},
		{"/plausible-alternative", "A Plausible alternative for product questions.", "A practical comparison for teams that need product analytics, native SDKs and browser-local reports without surveillance tooling.", "ALTERNATIVE GUIDE", AlternativeContent("Plausible", "/vs/plausible")},
		{"/umami-alternative", "An Umami alternative with product depth.", "Compare Nanolytica and Umami when privacy-friendly traffic reporting needs events, funnels, retention and local AI.", "ALTERNATIVE GUIDE", AlternativeContent("Umami", "/vs/umami")},
		{"/posthog-alternative", "A PostHog alternative for lean teams.", "A focused alternative for teams that want product analytics without session replay, invasive profiles or operational overhead.", "ALTERNATIVE GUIDE", PostHogAlternativeContent()},
		{"/privacy-friendly-analytics", "Privacy-friendly analytics that still answer product questions.", "A guide to useful aggregate analytics without advertising identifiers, session replay or unnecessary personal data.", "PRIVACY GUIDE", PrivacyFriendlyAnalyticsContent()},
		{"/self-hosted-analytics", "Self-hosted analytics, with a managed escape hatch.", "Understand the tradeoffs between owning analytics infrastructure and using Nanolytica Cloud for a privacy-first product workflow.", "HOSTING GUIDE", SelfHostedAnalyticsContent()},
		{"/cookieless-analytics", "Cookieless analytics without the hand-waving.", "Learn what cookie-free collection can measure, what it cannot prove, and how to configure a responsible analytics setup.", "MEASUREMENT GUIDE", CookielessAnalyticsContent()},
		{"/analytics-for-saas", "Analytics for SaaS teams that need decisions, not surveillance.", "A practical SaaS analytics model for activation, engagement, conversion and retention using aggregate product signals.", "SAAS GUIDE", SaaSAnalyticsContent()},
	}
}
