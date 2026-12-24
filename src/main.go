package main

import (
	"context"
	"flag"
	"fmt"
	"keepup/src/config"
	"keepup/src/cve"
	"keepup/src/handler"
	"keepup/src/metrics"
	"keepup/src/packagenames"
	"keepup/src/portfolio"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/redis/go-redis/v9"
)

var (
	server             *http.Server
	shutdownWaiter     sync.WaitGroup
	PackageHandler     *handler.PackageVersionsHandler
	kubeClusterHandler *handler.KubernetesClusterMiddleware
	buildVersion       string
)

func main() {
	run := flag.String("run", "", "run task and exit: cve")
	flag.Parse()
	if flag.NArg() > 0 || (*run != "" && *run != "cve") {
		log.Fatalf("Invalid arguments: %v", os.Args[1:])
	}

	ctx := context.Background()

	db, err := strconv.Atoi(config.GetConfig().REDIS_DBNO)
	if err != nil {
		log.Fatalf("Can't configure REDIS_DBNO: %v", err)
	}
	con := redis.NewClient(&redis.Options{
		Addr: fmt.Sprintf("%s:%s", config.GetConfig().REDIS_ADDR, config.GetConfig().REDIS_PORT),
		DB:   db,
	})

	ttlSeconds, err := strconv.Atoi(config.GetConfig().TTL_SECONDS)
	if err != nil {
		log.Fatalf("Can't configure TTL_SECONDS: %v", err)
	}

	cveTTLSeconds, err := strconv.Atoi(config.GetConfig().CVE_TTL_SECONDS)
	if err != nil {
		log.Fatalf("Can't configure CVE_TTL_SECONDS: %v", err)
	}

	packageNames, err := packagenames.Parse(config.GetConfig().PACKAGE_NAMES)
	if err != nil {
		log.Fatalf("Can't configure PACKAGE_NAMES: %v", err)
	}

	if *run == "cve" {
		if err := cve.RunCVECollection(ctx, con, cveTTLSeconds, packageNames); err != nil {
			log.Fatalf("CVE collection: %v", err)
		}
		return
	}

	PackageHandler = &handler.PackageVersionsHandler{
		PackageVersions: &handler.PackageVersionss{
			Items: make(map[uuid.UUID]handler.PackageVersions),
		},
		Client:       con,
		Context:      ctx,
		ApiToken:     config.GetConfig().API_TOKEN,
		TTL:          ttlSeconds,
		PackageNames: packageNames,
	}

	kubeClusterHandler = &handler.KubernetesClusterMiddleware{
		Clusters: &handler.KubernetesClusters{
			Items: make(map[uuid.UUID]handler.KubernetesCluster),
		},
		Context:      ctx,
		Client:       con,
		ApiToken:     config.GetConfig().API_TOKEN,
		TTL:          ttlSeconds,
		PackageNames: packageNames,
	}

	packageCollector := metrics.PackageVersionsCollector{
		PackageInfo: PackageHandler,
	}

	HelmCollector := metrics.KubernetesClusterCollector{
		ClusterInfo: kubeClusterHandler,
	}

	cveCollector := metrics.CVECollector{
		Client:  con,
		Context: ctx,
	}

	prometheus.MustRegister(packageCollector)
	prometheus.MustRegister(HelmCollector)
	prometheus.MustRegister(cveCollector)
	prometheus.MustRegister(metrics.CVECountCollector{
		PackageInfo: PackageHandler,
		ClusterInfo: kubeClusterHandler,
	})

	if dir := os.Getenv("PORTFOLIO_DIR"); dir != "" {
		catalog, err := portfolio.LoadDir(dir)
		if err != nil {
			log.Fatalf("Can't load maintenance portfolio from %s: %v", dir, err)
		}
		log.Printf("Loaded maintenance portfolio for %d team(s) from %s, shared norms: %t", len(catalog.Teams), dir, catalog.Defaults != nil)
		prometheus.MustRegister(metrics.MaintenanceCollector{
			Portfolio:   catalog,
			PackageInfo: PackageHandler,
			ClusterInfo: kubeClusterHandler,
		})
	}

	shutdownWaiter.Add(1)
	configureServer()
	initSignalHandler()
	initRouting()
	startServer()
	shutdownWaiter.Wait()
	log.Println("Exiting server")
}

func configureServer() {
	log.Printf("Creating server on port %s.", config.GetConfig().LISTEN_PORT)
	server = &http.Server{
		Addr:         fmt.Sprintf(":%s", config.GetConfig().LISTEN_PORT),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	server.RegisterOnShutdown(func() {
		log.Println("Shutting down server.")
		handler.FlushBufferOnShutdown(&shutdownWaiter)
	})
}

func initSignalHandler() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGINT)
	go handleSignal(server, sigChan)
}

func initRouting() {
	http.Handle("/metrics", promhttp.Handler())
	http.HandleFunc("/package-version", PackageHandler.Handler())
	http.HandleFunc("/helm-cluster", kubeClusterHandler.Handler())
	http.HandleFunc("/healthcheck", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})
}

func startServer() {
	log.Printf("Starting http server. Build [%s]", buildVersion)
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatalf("HTTP server ListenAndServe: %v.", err)
		shutdownWaiter.Done()
	}
}

func handleSignal(server *http.Server, signals <-chan os.Signal) {
	log.Println("Listening OS signals.")
	for sig := range signals {
		log.Printf("OS signal received [%s].", sig.String())
		if err := server.Shutdown(context.Background()); err != nil {
			log.Fatalf("HTTP server Shutdown: %v.", err)
		}
	}
}
