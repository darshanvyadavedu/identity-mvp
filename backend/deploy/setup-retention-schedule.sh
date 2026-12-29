#!/usr/bin/env bash
# One-time setup: Cloud Scheduler calls POST /internal/retention every 7 minutes, so
# selfies past their time limit are deleted even while nobody uses the service.
# Safe to run again. Run as a project owner, after the version with that route is live.
#
# The job signs in as its own account, which may only call the identity service.
# No keys or secret values are involved.
set -euo pipefail

project=causal-scarab-465420-n2
region=us-central1
service=identity-service
job=identity-retention
account=retention-scheduler@$project.iam.gserviceaccount.com
g() { gcloud --project "$project" --quiet "$@"; }
exists() { g "$@" >/dev/null 2>&1; }

g services enable cloudscheduler.googleapis.com

exists iam service-accounts describe "$account" ||
  { g iam service-accounts create retention-scheduler --display-name "Identity clean-up schedule"; sleep 15; }

g run services add-iam-policy-binding "$service" --region "$region" \
  --role roles/run.invoker --member "serviceAccount:$account" >/dev/null

url=$(g run services describe "$service" --region "$region" --format 'value(status.url)')
action=create
if exists scheduler jobs describe "$job" --location "$region"; then action=update; fi
g scheduler jobs "$action" http "$job" --location "$region" \
  --schedule '*/7 * * * *' --time-zone Etc/UTC \
  --uri "$url/internal/retention" --http-method POST \
  --oidc-service-account-email "$account" --oidc-token-audience "$url" \
  --attempt-deadline 60s --max-retry-attempts 2 >/dev/null

echo "done: $job calls $url/internal/retention every 7 minutes"
