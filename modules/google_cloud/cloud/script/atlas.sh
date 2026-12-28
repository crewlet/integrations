# See more in the atlas: an account that may only search what each of Crewlet's projects runs, by name and type.
gcloud services enable cloudasset.googleapis.com --project="$IDENTITY" --format=none ||
  fail "enable the Cloud Asset API in the identity project"
if ! gcloud iam service-accounts describe "$ATLAS" --project="$IDENTITY" --format='value(email)' >/dev/null 2>&1; then
  gcloud iam service-accounts create crewlet-atlas --project="$IDENTITY" --display-name="Crewlet atlas" \
    --description="Searches what Crewlet's projects run, by name and type, for the atlas" --format=none ||
    fail "create the atlas's service account"
fi
grant gcloud projects add-iam-policy-binding "$IDENTITY" --member="serviceAccount:$ATLAS" \
  --role=roles/serviceusage.serviceUsageConsumer --condition=None --format=none ||
  fail "let the atlas's service account call the Cloud Asset API"
grant gcloud iam service-accounts add-iam-policy-binding "$ATLAS" --project="$IDENTITY" \
  --role=roles/iam.workloadIdentityUser --format=none --member="$CREWLET" ||
  fail "let Crewlet act as the atlas's service account"
for P in $(gcloud projects list --filter=lifecycleState:ACTIVE --format='value(projectId)'); do
  [ "$P" = "$IDENTITY" ] && continue
  gcloud projects get-iam-policy "$P" --flatten='bindings[].members' \
    --filter="bindings.members:serviceAccount:$PROV" --format='value(bindings.role)' 2>/dev/null | grep -q . || continue
  custom "$P" crewletAtlasReader "Crewlet Atlas reader" \
    "Search resources by name and type, for Crewlet's atlas. Do not add permissions." cloudasset.assets.searchAllResources &&
    grant gcloud projects add-iam-policy-binding "$P" --member="serviceAccount:$ATLAS" \
      --role="projects/$P/roles/crewletAtlasReader" --condition=None --format=none &&
    echo "The atlas reads $P" >&2 ||
    echo "The atlas can't read $P yet: an Owner of $P can run this again" >&2
done
