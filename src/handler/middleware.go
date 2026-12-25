package handler

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"keepup/src/packagenames"
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type PackageVersionsHandler struct {
	PackageVersions *PackageVersionss
	Client          *redis.Client
	Context         context.Context
	ApiToken        string
	TTL             int
	PackageNames    packagenames.Map
}
type PackageDocument struct {
	Packages map[string]string `json:"packages"`
}

type ResponseDocument struct {
	ID       uuid.UUID                `json:"id"`
	Packages map[string]PackageDetail `json:"packages"`
}

type IDDocumentPackage struct {
	ID uuid.UUID `json:"id"`
}

type KubernetesClusterMiddleware struct {
	Clusters     *KubernetesClusters
	Client       *redis.Client
	Context      context.Context
	ApiToken     string
	TTL          int
	PackageNames packagenames.Map
}

type ClusterDocument struct {
	Cluster KubernetesCluster `json:"cluster"`
}

type IDClusterDocument struct {
	ID uuid.UUID `json:"id"`
}

func FlushBufferOnShutdown(shutdownWaiter *sync.WaitGroup) {
	// TODO: cleanup logic
	shutdownWaiter.Done()
}

func methodNotAllowedResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusMethodNotAllowed)
	io.WriteString(w, "METHOD NOT ALLOWED")
}

// withAuth checks the x-api-token header against apiToken, then dispatches
// to the handler registered for the request method in methods. Every
// dispatched handler responds with application/json.
func withAuth(apiToken string, methods map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("x-api-token")
		if subtle.ConstantTimeCompare([]byte(token), []byte(apiToken)) != 1 {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "FORBIDDEN")
			logRequest(r, http.StatusForbidden, `error="invalid x-api-token"`)
			return
		}
		handlerFunc, ok := methods[strings.ToUpper(r.Method)]
		if !ok {
			methodNotAllowedResponse(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handlerFunc(w, r)
	}
}

func (p *PackageVersionsHandler) handleInsertPackages(w http.ResponseWriter, r *http.Request) {
	var req PackageDocument
	var res IDDocumentPackage

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		logRequest(r, http.StatusBadRequest, errorDetails(err))
		http.Error(w, "Invalid request payload", http.StatusBadRequest)
		return
	}

	cleanedPackages := make(map[string]string)
	for key, value := range req.Packages {
		if key != "host_ip" && key != "data_center" && key != "team" && key != "environment" {
			cleanedPackages[key] = value
		}
	}

	convertedPackages := make(map[string]PackageDetail)
	for name, version := range cleanedPackages {
		convertedPackages[name] = PackageDetail{
			CurrentVersion: version,
		}
	}

	pkg := PackageVersions{
		DataCenterPkg: req.Packages["data_center"],
		HostIPPkg:     req.Packages["host_ip"],
		Team:          req.Packages["team"],
		Environment:   req.Packages["environment"],
		Packages:      convertedPackages,
	}

	ttl := p.TTL

	id, err := p.PackageVersions.Insert(pkg, p.Context, p.Client, func(packageName, version string) (string, string, error) {
		return queryEndOfLifeAPI(packageName, version, p.Context, p.Client, p.PackageNames)
	}, ttl)

	if errors.Is(err, ErrInvalidEnvironment) {
		logRequest(r, http.StatusBadRequest, pkg.logDetails()+" "+errorDetails(err))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		logRequest(r, http.StatusInternalServerError, pkg.logDetails()+" "+errorDetails(err))
		http.Error(w, "Failed to insert package data", http.StatusInternalServerError)
		return
	}

	logRequest(r, http.StatusOK, pkg.logDetails())
	res = IDDocumentPackage{ID: id}
	err = json.NewEncoder(w).Encode(res)
	if err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

func (p *PackageVersionsHandler) handleGetPackages(w http.ResponseWriter, r *http.Request) {
	var req IDDocumentPackage

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	pkg, err := p.PackageVersions.Retrieve(req.ID, p.Context, p.Client)
	if err == ErrIDNotFoundPackage {
		http.Error(w, "Packages data not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Failed to retrieve packages data", http.StatusInternalServerError)
		return
	}

	err = json.NewEncoder(w).Encode(ResponseDocument{
		ID:       pkg.IDPkg,
		Packages: pkg.Packages,
	})
	if err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

func (s *PackageVersionsHandler) Handler() http.HandlerFunc {
	return withAuth(s.ApiToken, map[string]http.HandlerFunc{
		"GET": s.handleGetPackages,
		"PUT": s.handleInsertPackages,
	})
}

func (s *KubernetesClusterMiddleware) Handler() http.HandlerFunc {
	return withAuth(s.ApiToken, map[string]http.HandlerFunc{
		"GET": s.handleGetClusterByID,
		"PUT": s.handleInsertCluster,
	})
}

func (s *KubernetesClusterMiddleware) handleInsertCluster(w http.ResponseWriter, r *http.Request) {
	var cluster KubernetesCluster
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		logRequest(r, http.StatusBadRequest, errorDetails(err))
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(body, &cluster); err != nil {
		logRequest(r, http.StatusBadRequest, errorDetails(err))
		http.Error(w, "Invalid JSON format", http.StatusBadRequest)
		return
	}

	id, err := s.Clusters.InsertClusterData(cluster, s.Context, s.Client, func(chartName, version string) (string, string, error) {
		return queryEndOfLifeAPI(chartName, version, s.Context, s.Client, s.PackageNames)
	}, s.TTL)
	if errors.Is(err, ErrInvalidEnvironment) {
		logRequest(r, http.StatusBadRequest, cluster.logDetails()+" "+errorDetails(err))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		logRequest(r, http.StatusInternalServerError, cluster.logDetails()+" "+errorDetails(err))
		http.Error(w, "Failed to store data", http.StatusInternalServerError)
		return
	}

	logRequest(r, http.StatusCreated, cluster.logDetails())
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(IDClusterDocument{ID: id})
}

func (s *KubernetesClusterMiddleware) handleGetClusterByID(w http.ResponseWriter, r *http.Request) {
	var req IDClusterDocument

	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		http.Error(w, "Invalid JSON request", http.StatusBadRequest)
		return
	}

	cluster, err := s.Clusters.RetrieveCluster(req.ID, s.Context, s.Client)
	if err == ErrClusterNotFound {
		http.Error(w, "Cluster not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	res := ClusterDocument{Cluster: cluster}
	if err := json.NewEncoder(w).Encode(res); err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}
