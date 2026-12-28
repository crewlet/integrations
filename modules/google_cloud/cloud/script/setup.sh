IDENTITY=@identity@
PROV=crewlet-provisioner@"$IDENTITY".iam.gserviceaccount.com
ATLAS=crewlet-atlas@"$IDENTITY".iam.gserviceaccount.com

# Before anything changes: an active account, and a project used only for Crewlet.
EMPTY="Run this in a new, empty project used only for Crewlet: its provisioner administers every service account of the project, so it could change or act as each of them."
[ -n "$(gcloud config get-value account 2>/dev/null)" ] ||
  stop "Cloud Shell has no active account. Run gcloud auth login, then run this again."
case "$(gcloud projects describe "$IDENTITY" --format='value(lifecycleState)' 2>/dev/null)" in
  ACTIVE) ;;
  "")
    gcloud projects create "$IDENTITY" --name="Crewlet" --format=none ||
      stop "$IDENTITY does not exist and could not be created (Google says why above). Create it on the new project page, or type another ID in Crewlet and copy the new script." ;;
  *)
    stop "$IDENTITY is being deleted. Restore it with gcloud projects undelete $IDENTITY, or type another ID in Crewlet and copy the new script." ;;
esac
APIS="$(gcloud services list --enabled --project="$IDENTITY" --format='value(config.name)')" ||
  fail "read the APIs enabled on $IDENTITY"
has() { case $'\n'"$APIS"$'\n' in *$'\n'"$1.googleapis.com"$'\n'*) return 0 ;; esac; return 1; }
APPS=""
has firebase && APPS="${APPS:+$APPS, }Firebase"
has appengine && APPS="${APPS:+$APPS, }App Engine"
has compute && APPS="${APPS:+$APPS, }Compute Engine"
has run && APPS="${APPS:+$APPS, }Cloud Run"
has cloudfunctions && APPS="${APPS:+$APPS, }Cloud Functions"
has container && APPS="${APPS:+$APPS, }GKE"
[ -z "$APPS" ] || stop "$IDENTITY runs workloads ($APPS). $EMPTY"
if has iam; then
  ACCOUNTS="$(gcloud iam service-accounts list --project="$IDENTITY" --format='value[separator="|"](email,description)')" ||
    fail "list the service accounts of $IDENTITY"
  N=0 OTHER=""
  while IFS= read -r SA; do
    case "$SA" in
      "" | "$PROV|"* | "$ATLAS|"* | crewlet-reader@*"|@reader@") continue ;;
      ca-*"|@agent@"* | cg-*"|@agent@"*) continue ;;
    esac
    N=$((N + 1)) OTHER="${OTHER:-${SA%%|*}}"
  done <<<"$ACCOUNTS"
  [ "$N" -eq 0 ] || stop "$IDENTITY holds service accounts that Crewlet did not make: $N, such as $OTHER. $EMPTY"
fi

gcloud services enable @apis@ \
  --project="$IDENTITY" --format=none || fail "enable the identity project's APIs"

if ! gcloud iam service-accounts describe "$PROV" --project="$IDENTITY" --format='value(email)' >/dev/null 2>&1; then
  gcloud iam service-accounts create crewlet-provisioner --project="$IDENTITY" --display-name="Crewlet provisioner" \
    --description="Creates and manages the service accounts of Crewlet's agents" --format=none ||
    fail "create the provisioner"
fi
# It may turn on an API in this project, so that Crewlet turns on those of a Google product itself.
custom "$IDENTITY" crewletApiEnabler "Crewlet API enabler" \
  "Turn on the APIs of the Google products Crewlet is given. Do not add permissions." @enable@ ||
  fail "make the role that lets Crewlet turn on APIs"
for ROLE in roles/iam.serviceAccountAdmin roles/serviceusage.serviceUsageViewer "projects/$IDENTITY/roles/crewletApiEnabler"; do
  grant gcloud projects add-iam-policy-binding "$IDENTITY" --member="serviceAccount:$PROV" \
    --role="$ROLE" --condition=None --format=none || fail "grant the provisioner $ROLE"
done

# Whom the project trusts: what this connection of Crewlet's signs with its key, whose public half this is.
cat > "$DIR/jwks.json" <<'CREWLET_JWKS'
@jwks@
CREWLET_JWKS
if ! gcloud iam workload-identity-pools describe crewlet --project="$IDENTITY" --location=global \
  --format='value(name)' >/dev/null 2>&1; then
  gcloud iam workload-identity-pools create crewlet --project="$IDENTITY" --location=global \
    --display-name="Crewlet engines" --format=none || fail "create the workload identity pool"
fi
PROVIDER=(crewlet-engine --project="$IDENTITY" --location=global --workload-identity-pool=crewlet)
HOW=create-oidc
gcloud iam workload-identity-pools providers describe "${PROVIDER[@]}" --format='value(name)' >/dev/null 2>&1 && HOW=update-oidc
gcloud iam workload-identity-pools providers "$HOW" "${PROVIDER[@]}" --display-name="Crewlet engine" \
  --issuer-uri="https://crewlet.invalid/$IDENTITY" --attribute-mapping="google.subject=assertion.sub" \
  --attribute-condition="assertion.sub == 'crewlet:$IDENTITY'" --jwk-json-path="$DIR/jwks.json" --format=none ||
  fail "make the provider with Crewlet's key"
NUMBER="$(gcloud projects describe "$IDENTITY" --format='value(projectNumber)')" && [ -n "$NUMBER" ] ||
  fail "read the identity project's number"
CREWLET="principal://iam.googleapis.com/projects/$NUMBER/locations/global/workloadIdentityPools/crewlet/subject/crewlet:$IDENTITY"
grant gcloud iam service-accounts add-iam-policy-binding "$PROV" --project="$IDENTITY" \
  --role=roles/iam.workloadIdentityUser --format=none --member="$CREWLET" ||
  fail "let Crewlet act as the provisioner"
