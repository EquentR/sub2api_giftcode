package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"sub2api-giftcode/backend/internal/app"
	"sub2api-giftcode/backend/internal/config"
	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/httpapi"
	"sub2api-giftcode/backend/internal/mail"
	"sub2api-giftcode/backend/internal/sub2api"
)

const walCheckpointInterval = 15 * time.Minute

func main() {
	var configPath string
	flag.StringVar(&configPath, "config", "../config.yaml", "path to config file")
	flag.Parse()

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	err = os.MkdirAll(filepath.Dir(cfg.Database.Path), 0755)
	if err != nil {
		log.Fatalf("mkdir: %v", err)
	}

	store, err := db.Open(cfg.Database.Driver, cfg.Database.Path)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.Migrate(ctx); err != nil {
		log.Fatalf("migrate database: %v", err)
	}

	upstream := sub2api.NewClient(cfg.Sub2API.BaseURL, cfg.Sub2API.AdminAPIKey)
	mailer := mail.New(mail.Config{
		SMTPHost:       cfg.Mail.SMTPHost,
		SMTPPort:       cfg.Mail.SMTPPort,
		SMTPUsername:   cfg.Mail.SMTPUsername,
		SMTPPassword:   cfg.Mail.SMTPPassword,
		FromAddress:    cfg.Mail.FromAddress,
		AdminToAddress: cfg.Mail.AdminToAddress,
		SubjectPrefix:  cfg.Mail.SubjectPrefix,
	})
	service := app.New(cfg, store, upstream, mailer)
	if err := service.MigrateLegacySubscriptionExtensionEvents(ctx); err != nil {
		log.Fatalf("migrate legacy subscription extension events: %v", err)
	}
	if err := service.RecoverStaleSubscriptionExtensionEvents(ctx); err != nil {
		log.Fatalf("recover subscription extension events: %v", err)
	}
	if err := service.RecoverStaleBalanceOperations(ctx); err != nil {
		log.Fatalf("recover balance operations: %v", err)
	}
	router := httpapi.NewRouter(cfg, service)

	runCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	if cfg.Sync.IntervalSeconds > 0 {
		go runSyncLoop(runCtx, service, time.Duration(cfg.Sync.IntervalSeconds)*time.Second)
	}
	walCheckpointDone := make(chan struct{})
	go func() {
		defer close(walCheckpointDone)
		runWALCheckpointLoop(runCtx, store.CheckpointWAL, walCheckpointInterval)
	}()
	concurrencyMonitorDone := make(chan struct{})
	go func() {
		defer close(concurrencyMonitorDone)
		runSubscriptionConcurrencyLoop(runCtx, service.ReconcileSubscriptionConcurrency, 30*time.Minute)
	}()
	resetPeriodMonitorDone := make(chan struct{})
	go func() {
		defer close(resetPeriodMonitorDone)
		service.RunSubscriptionResetLoop(runCtx, time.Duration(cfg.Sync.IntervalSeconds)*time.Second)
	}()
	bonusGrantMonitorDone := make(chan struct{})
	go func() {
		defer close(bonusGrantMonitorDone)
		service.RunSubscriptionResetBonusLoop(runCtx, time.Duration(cfg.Sync.IntervalSeconds)*time.Second)
	}()
	auxSchedulerDone := make(chan struct{})
	go func() {
		defer close(auxSchedulerDone)
		service.RunAuxSchedulerLoop(runCtx, time.Duration(cfg.AuxScheduler.IntervalSeconds)*time.Second)
	}()
	balanceSchedulerDone := make(chan struct{})
	go func() {
		defer close(balanceSchedulerDone)
		service.RunBalanceScheduleLoop(runCtx)
	}()
	balanceOperationDone := make(chan struct{})
	go func() {
		defer close(balanceOperationDone)
		service.RunBalanceOperationLoop(runCtx)
	}()
	platformQuotaDone := make(chan struct{})
	go func() {
		defer close(platformQuotaDone)
		service.RunPlatformQuotaLoop(runCtx)
	}()
	platformQuotaSchedulerDone := make(chan struct{})
	go func() {
		defer close(platformQuotaSchedulerDone)
		service.RunPlatformQuotaScheduleLoop(runCtx)
	}()

	srv := &http.Server{
		Addr:              cfg.App.ListenAddr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-runCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("sub2api giftcode backend listening on %s", cfg.App.ListenAddr)
	listenErr := srv.ListenAndServe()
	cancel()
	<-walCheckpointDone
	<-concurrencyMonitorDone
	<-resetPeriodMonitorDone
	<-bonusGrantMonitorDone
	<-auxSchedulerDone
	<-balanceSchedulerDone
	<-balanceOperationDone
	<-platformQuotaDone
	<-platformQuotaSchedulerDone
	if listenErr != nil && listenErr != http.ErrServerClosed {
		log.Fatalf("server error: %v", listenErr)
	}
}

func runWALCheckpointLoop(ctx context.Context, checkpoint func(context.Context) (db.WALCheckpointStats, error), interval time.Duration) {
	if interval <= 0 {
		return
	}
	runWALCheckpoint(ctx, checkpoint)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runWALCheckpoint(ctx, checkpoint)
		}
	}
}

func runWALCheckpoint(ctx context.Context, checkpoint func(context.Context) (db.WALCheckpointStats, error)) {
	stats, err := checkpoint(ctx)
	if err != nil {
		log.Printf("sqlite WAL checkpoint failed: %v", err)
		return
	}
	log.Printf(
		"sqlite WAL checkpoint: busy=%d log_frames=%d checkpointed_frames=%d wal_size_bytes=%d",
		stats.Busy,
		stats.LogFrames,
		stats.CheckpointedFrames,
		stats.WALSizeBytes,
	)
}

func runSyncLoop(ctx context.Context, service *app.Service, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := service.SyncRedeemCodes(ctx); err != nil {
				log.Printf("sync redeem codes failed: %v", err)
			}
		}
	}
}

func runSubscriptionConcurrencyLoop(ctx context.Context, reconcile func(context.Context) error, interval time.Duration) {
	if err := reconcile(ctx); err != nil {
		log.Printf("reconcile subscription concurrency failed: %v", err)
	}
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := reconcile(ctx); err != nil {
				log.Printf("reconcile subscription concurrency failed: %v", err)
			}
		}
	}
}
