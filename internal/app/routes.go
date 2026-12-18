package app

import (
	"job-agent-api/internal/api"
	"job-agent-api/internal/database"
	"job-agent-api/internal/middleware"

	"github.com/labstack/echo/v5"
)

func registerRoutes(e *echo.Echo, deps Dependencies) {
	withDB := func(handler func(*echo.Context, *database.Database) error) echo.HandlerFunc {
		return func(c *echo.Context) error { return handler(c, deps.Database) }
	}
	jobList := api.NewJobListHandler(deps.JobList)
	roles := api.NewRoleHandler(deps.Roles)
	extract := api.NewExtractHandler(deps.Extractor)

	public := e.Group("/api/v1")

	// Autenticação e recuperação de conta.
	public.POST("/login", withDB(api.Login))
	public.POST("/register", withDB(api.Register))
	public.POST("/refresh-token", withDB(api.RefreshToken))
	public.POST("/forgot-password", withDB(api.ForgotPassword))
	public.POST("/reset-password", withDB(api.ResetPassword))
	public.POST("/verify-email", withDB(api.VerifyEmail))
	public.POST("/resend-confirmation", withDB(api.ResendConfirmation))

	// Login com Google (OAuth, sem JWT da aplicação).
	public.POST("/login/google", withDB(api.LoginGoogle))

	// Integrações e catálogo público.
	public.POST("/sync", withDB(api.SyncJobsEmbeddings))
	public.POST("/extract", extract.Handle)
	public.POST("/webhook/stripe", withDB(api.StripeWebhook))
	public.GET("/plans", withDB(api.GetPlans))

	// Análise de currículo para visitantes, com limites independentes por IP.
	public.POST("/cv-analysis/public", withDB(api.AnalyzeCvPublic))
	public.POST("/cv-analysis/public/improved-cv", api.GenerateImprovedCvPublic)

	private := public.Group("")
	private.Use(middleware.JWTMiddleware)

	// Pagamentos e assinatura do próprio usuário.
	private.POST("/checkout/session/:planId", withDB(api.CreatePaymentSession))
	private.GET("/subscriptions/me", withDB(api.GetMySubscription))
	private.POST("/subscriptions/me/cancel", withDB(api.CancelMySubscription))
	private.POST("/subscriptions/me/resume", withDB(api.ResumeMySubscription))
	private.POST("/subscriptions/me/portal-session", withDB(api.CreateBillingPortalSession))
	private.GET("/subscriptions/me/invoices", withDB(api.GetMyInvoices))

	// Vagas.
	private.GET("/jobs", jobList)
	private.GET("/jobs/:jobId", withDB(api.GetJobById))
	private.POST("/jobs/:jobId/rate", withDB(api.RateJob))
	private.POST("/jobs/:jobId/cv", withDB(api.GenerateCv))

	// Perfil, preferências e busca do usuário.
	private.GET("/profile", withDB(api.GetUserProfile))
	private.PUT("/profile", withDB(api.UpdateProfile))
	private.PUT("/change-password", withDB(api.ChangePassword))
	private.GET("/statistics", withDB(api.GetUserStatistics))
	private.POST("/preferences", withDB(api.SetUserPreferences))
	private.GET("/preferences", withDB(api.GetUserPreferences))
	private.GET("/search-query", withDB(api.GetUserSearchQuery))

	// Currículos.
	private.POST("/cv", withDB(api.UploadCv))
	private.GET("/cv", withDB(api.GetUserCv))
	private.GET("/cv/:cvId", withDB(api.GetCvById))
	private.GET("/cv/generated", withDB(api.GetGeneratedCvs))

	// Análise de currículo autenticada.
	private.POST("/cv-analysis", withDB(api.AnalyzeCv))
	private.POST("/cv-analysis/improved-cv", api.GenerateImprovedCv)
	private.GET("/cv-analysis", withDB(api.GetCvAnalyses))
	private.GET("/cv-analysis/:analysisId", withDB(api.GetCvAnalysisById))

	// Perguntas.
	private.GET("/questions", withDB(api.GetQuestions))
	private.PUT("/questions/:questionId", withDB(api.EditQuestion))
	private.POST("/questions", withDB(api.AnswerQuestion))

	// Candidaturas.
	private.POST("/applications", withDB(api.ApplyToJob))
	private.GET("/applications", withDB(api.GetApplications))
	private.POST("/applications/:applicationId/rate", withDB(api.RateApplication))

	admin := private.Group("/admin")
	admin.Use(middleware.AdminMiddleware)

	// Execuções do scraper e consultas de busca.
	admin.GET("/scrapper/logs/:searchQueryId", withDB(api.GetScrapperLogs))
	admin.GET("/scrapper/jobs/:executionId", withDB(api.GetScrapperExecutionJobs))
	admin.GET("/search-queries", withDB(api.GetSearchQueries))

	// Cargos.
	admin.GET("/roles", roles.List)
	admin.GET("/roles/:id", roles.Get)
	admin.POST("/roles", roles.Create)
	admin.PUT("/roles/:id", roles.Update)
	admin.DELETE("/roles/:id", roles.Deactivate)

	// Planos e assinaturas.
	admin.GET("/plans", withDB(api.GetAdminPlans))
	admin.PUT("/plans/:planId/limits", withDB(api.UpdatePlanLimits))
	admin.GET("/subscriptions", withDB(api.GetSubscriptions))
	admin.GET("/subscriptions/:subscriptionId", withDB(api.GetSubscriptionDetails))
	admin.GET("/users/:userId/subscriptions", withDB(api.GetUserSubscriptions))
}
