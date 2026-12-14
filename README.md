# Concurrent Natural-Language News CLI with Local LLM & Kubernetes

A concurrent Go command-line application that translates natural-language news questions into structured search parameters using an offline local Large Language Model (`qwen2.5:0.5b` via Ollama), retrieves and caches articles from NewsAPI in SQLite, and synthesizes intent-aware answers—deployed on Kubernetes with strict network egress isolation for the LLM and automated testing in Jenkins.

---

## Features

- **Natural-Language Query Parsing & Intent Synthesis:** Uses a local `qwen2.5:0.5b` model via Ollama to extract search topics, date ranges, article counts, and user intent (`list`, `summary`, or `favorite`), then generates grounded responses from retrieved articles.
- **Multi-User Goroutine Concurrency:** Supports simultaneous user queries using Go goroutines, channels, and worker pools, coordinating same-topic requests to prevent duplicate API calls while allowing distinct topics to run in parallel.
- **Persistent SQLite Caching (`modernc.org/sqlite`):** Implements a 1-hour TTL cache with topic normalization, article deduplication, UTC date-boundary tracking, and automatic range expansion when a follow-up query requests more articles or a wider date window.
- **Lightweight Multi-Stage Containers:**
  - `Dockerfile`: Compiles a static Go binary (`CGO_ENABLED=0`) into a `FROM scratch` runtime (~13 MB).
  - `Dockerfile.ollama`: Strips unused GPU backends (CUDA/Vulkan/MLX) from `ollama/ollama:0.40.22` onto `ubuntu:24.04`, reducing the runtime image from ~8.56 GB to ~254 MB (~97% reduction).
- **Kubernetes Deployment with LLM Internet Isolation:** Separates `news-cli` and `ollama` into distinct pods inside the `project3-news` namespace, backed by PersistentVolumeClaims (`news-db-pvc`, `ollama-models-pvc`), Kubernetes Secrets (`newsapi-secret`), and a `NetworkPolicy` (`ollama-deny-internet-egress`) blocking outbound internet access from the LLM pod.
- **Continuous Integration with Jenkins:** Automated build and unit/concurrency test pipeline (`Jenkinsfile`) executed incrementally across feature milestones.

---

## Repository Structure

```text
├── cmd/news-cli/          # CLI entrypoint and concurrent user session loop
├── internal/
│   ├── llm/               # Local Ollama HTTP client, prompt engineering, & JSON fallback parser
│   ├── newsapi/           # NewsAPI HTTP client with header auth, timeouts, & filtering
│   ├── service/           # Query orchestration, worker pools, & SQLite cache management
│   └── storage/           # Pure-Go SQLite schema, deduplication, & TTL expiration logic
├── test/                  # Automated unit, caching, and concurrency test suite
├── k8s/                   # Kubernetes manifests & live cluster state evidence
│   ├── 01-namespace.yaml  # project3-news namespace
│   ├── 02-ollama.yaml     # Ollama Deployment, ClusterIP Service, PVC, & egress NetworkPolicy
│   ├── 03-news-cli.yaml   # Interactive news-cli Deployment & SQLite PVC
│   └── evidence/          # Cluster verification screenshots & exported state YAML
├── jenkins/               # Jenkins container setup & build evidence logs
├── Dockerfile             # Multi-stage static Go build (~13 MB)
├── Dockerfile.ollama      # CPU-only optimized Ollama runtime (~254 MB)
└── Jenkinsfile            # CI pipeline definition
```

---

## Prerequisites

- **Docker Desktop** with **Kubernetes** enabled (single-node Kubeadm or Kind cluster) and `kubectl` configured.
- **Go 1.24+** (optional, for running `go test` or compiling locally outside containers).
- A **NewsAPI** developer key stored in a local `.env` file (excluded from Git via `.gitignore`):
  ```env
  NEWSAPI_KEY=your_newsapi_key_here
  ```
- Local `qwen2.5:0.5b` model weights (~397 MB) stored in a Docker volume (`ollama_data`) so they can be staged offline into Kubernetes.

---

## Quick Start: Kubernetes Deployment

### 1. Build the Container Images
Build both the optimized CPU-only Ollama image and the Go CLI image locally:
```bash
docker build -t project3-ollama-cpu:0.40.22 -f Dockerfile.ollama .
docker build -t project3-news:latest .
```

### 2. Deploy Manifests & Secret to Kubernetes
Create the `project3-news` namespace, inject `NEWSAPI_KEY` from `.env` into a Kubernetes Secret, and apply all manifests:
```bash
kubectl apply -f k8s/01-namespace.yaml
kubectl create secret generic newsapi-secret \
  --namespace project3-news \
  --from-env-file=.env
kubectl apply -f k8s/02-ollama.yaml
kubectl apply -f k8s/03-news-cli.yaml
```

Verify that both pods reach `1/1 Running`:
```bash
kubectl get all,pvc,networkpolicy -n project3-news
```

### 3. Stage `qwen2.5:0.5b` Offline into the Ollama PVC
Because `ollama-deny-internet-egress` blocks outbound internet traffic from the `ollama` pod, copy the pre-downloaded model weights from your local `ollama_data` Docker volume into the Kubernetes pod:
```bash
docker run --rm -v ollama_data:/models alpine tar -cf - -C /models . | \
  kubectl exec -i -n project3-news deploy/ollama -- tar -xf - -C /root/.ollama

kubectl exec -n project3-news deploy/ollama -- ollama list
```

### 4. Run Interactive Multi-User Queries
Attach to the running `news-cli` pod:
```bash
kubectl attach -it -n project3-news deploy/news-cli
```
- Press **Enter** if the prompt does not appear immediately.
- Enter the number of concurrent queries to execute (e.g., `1` or `3`) and enter natural-language questions such as:
  - *"Give me 3 recent news stories about space exploration this week."*
  - *"Summarize cybersecurity news from the past 5 days."*
  - *"What is my favorite news of the day on artificial intelligence?"*
- Detach without stopping the pod using **`Ctrl+P` followed by `Ctrl+Q`**.

---

## Running Automated Tests

To run the Go unit, caching, and concurrency test suite locally (as executed in the Jenkins CI pipeline):
```bash
go test -v ./...
```
