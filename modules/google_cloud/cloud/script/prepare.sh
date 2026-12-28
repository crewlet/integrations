# only lets the provisioner change who has these roles on a project, and no other role. What an
# earlier run said under the same title goes, and with no roles there is none.
only() {
  local P="$1" TITLE="$2" ABOUT="$3" ROLES="$4" IS="" OLD
  local ADMIN=(--member="serviceAccount:$PROV" --role=roles/resourcemanager.projectIamAdmin --condition-from-file="$DIR/condition.yaml" --format=none)
  condition() { printf 'title: %s\ndescription: %s\nexpression: "%s"\n' "$TITLE" "$ABOUT" "$1" > "$DIR/condition.yaml"; }
  if [ -n "$ROLES" ]; then
    IS="api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly([$ROLES])"
    condition "$IS"
    grant gcloud projects add-iam-policy-binding "$P" "${ADMIN[@]}" || return 1
  fi
  gcloud projects get-iam-policy "$P" --flatten=bindings --filter="bindings.condition.title=\"$TITLE\"" \
    --format='value(bindings.condition.expression)' > "$DIR/conditions" || return 1
  while IFS= read -r OLD <&3; do
    if [ -n "$OLD" ] && [ "$OLD" != "$IS" ]; then
      condition "$OLD"
      gcloud projects remove-iam-policy-binding "$P" "${ADMIN[@]}" || return 1
    fi
  done 3< "$DIR/conditions"
}
# prepare lets agents be given a project: what each level adds is a list of its own that Crewlet
# may change there, and so are the roles that agents may ask for.
prepare() {
  gcloud services enable cloudresourcemanager.googleapis.com --project="$1" --format=none &&
    custom "$1" crewletOperator "Crewlet Operator" \
      "Restart and scale only, for Crewlet agents at the Operator level. Do not add permissions." "$OPERATOR" &&
    only "$1" "Crewlet Viewer roles only" "Crewlet may grant or revoke only the roles of the Viewer level." \
      "@viewer@" &&
    only "$1" "Crewlet Operator roles only" "Crewlet may grant or revoke only the roles that the Operator level adds." \
      "@operator@, 'projects/$1/roles/crewletOperator'" &&
    only "$1" "Crewlet Administer roles only" "Crewlet may grant or revoke only the roles that the Administer level adds." \
      "@administer@" &&
    only "$1" "Crewlet grants list" "Crewlet may grant or revoke only these roles, one agent at a time, on request." "$GRANTS" &&
    for ROLE in roles/serviceusage.serviceUsageViewer roles/iam.roleViewer; do
      grant gcloud projects add-iam-policy-binding "$1" --member="serviceAccount:$PROV" \
        --role="$ROLE" --condition=None --format=none || return 1
    done
}
OPERATOR=@may@
GRANTS="@grants@"
for P in @projects@; do
  prepare "$P" && echo "Agents may use $P" >&2 ||
    echo "$P could not be prepared (Google says why above): an Owner of $P can run this again" >&2
done
