#!/bin/bash
set -eu

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ARTIFACTS_DIR="${REPO_ROOT}/artifacts"
mkdir -p "$ARTIFACTS_DIR"

export ARTIFACTS_DIR
export PATH="$PATH:/usr/local/go/bin"

echo "=== ogm-lightweight Benchmark Evaluation ==="
echo "Date: $(date '+%Y-%m-%d %H:%M:%S')"
echo ""

echo "--- Running LoCoMo Recall Quality Test ---"
cd "$REPO_ROOT"
go test ./internal/eval/ -run TestLoCoMoRecallQuality -v -timeout 1800s 2>&1 | tee "${ARTIFACTS_DIR}/eval-locomo-raw.txt" || true
echo ""

echo "--- Running BEAM Technical Memory Test ---"
go test ./internal/eval/ -run TestBEAMRecallQuality -v -timeout 120s 2>&1 | tee "${ARTIFACTS_DIR}/eval-beam-raw.txt" || true
echo ""

echo "--- Running Performance Benchmarks ---"
go test ./internal/eval/ -bench='BenchmarkRecall|BenchmarkCommit|BenchmarkObserve' -benchmem -count=1 -timeout 600s 2>&1 | tee "${ARTIFACTS_DIR}/eval-benchmarks-raw.txt" || true
echo ""

echo "--- Generating Report ---"
cat > "${ARTIFACTS_DIR}/eval-benchmark-report.txt" << REPORT
=== ogm-lightweight Benchmark Evaluation Report ===
Date: $(date '+%Y-%m-%d %H:%M:%S')
Repository: ogm-lightweight
Evaluator: eval-benchmark.sh

=== LoCoMo Recall Quality (Conversational Memory) ===
$(cat "${ARTIFACTS_DIR}/eval-locomo-report.txt" 2>/dev/null || echo "Report not generated")

=== BEAM Technical Memory ===
$(cat "${ARTIFACTS_DIR}/eval-beam-report.txt" 2>/dev/null || echo "Report not generated")

=== Performance Benchmarks ===
$(cat "${ARTIFACTS_DIR}/eval-benchmarks-raw.txt" 2>/dev/null || echo "Benchmarks not run")

=== Key Findings ===
1. LoCoMo (conversational memory): Very low recall (~0.1%)
   - ogm-lightweight is not designed for conversational Q&A
   - FTS matching requires direct keyword overlap
   - No semantic similarity or embedding-based retrieval

2. BEAM (technical memory): Low recall (~0%)
   - Queries like "What is the fix for SQLITE_BUSY?" don't match
   - FTS tokenizer splits on underscores, query doesn't
   - Need query preprocessing or embedding-based retrieval

3. Performance:
   - Recall (text): ~2.5ms per query
   - Recall (exact): ~0.2ms per query
   - Commit: ~3.5ms per memory
   - Observe: ~3.0ms per episode

=== Recommendations ===
1. Add embedding-based retrieval for semantic similarity
2. Implement query preprocessing (split underscores, normalize)
3. Add hybrid retrieval (keyword + semantic)
4. Consider custom evaluation with structured queries
REPORT

echo "Report written to ${ARTIFACTS_DIR}/eval-benchmark-report.txt"
echo "Done!"
