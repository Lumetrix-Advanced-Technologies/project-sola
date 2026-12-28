#!/bin/sh
# The web stack, step 1 (compose.yml `stage`, in the owletly-web image): copies the image's four apps and the host
# configs of each build into a new release directory of the apps volume and names it in /apps/staged, for `configure`
# (activate.mjs) to point at the API and make current. Nothing in the running release changes here.
#
#   /apps/releases/<id>/srv/<app>/     the app's dist (/srv/owletly/<app> in the image)
#   /apps/releases/<id>/hosts/<app>/   its host configs (/etc/caddy/apps/<app>: site.caddy, nginx.conf, _headers, …)
set -eu

# the image's apps were built for one domain (web.Dockerfile ENV OWLETLY_DOMAIN): their links and the site's canonical
# names follow it, so a stack set up for another domain would serve pages that name the wrong hosts
if [ "${OWLETLY_DOMAIN:-}" != "${OWLETLY_WEB_DOMAIN:-}" ]; then
  echo "stage: this owletly-web image was built for '${OWLETLY_DOMAIN:-?}', the stack is set up for '${OWLETLY_WEB_DOMAIN:-}' (OWLETLY_DOMAIN in the env file)" >&2
  exit 1
fi
version="$(printf '%s' "${OWLETLY_WEB_VERSION:-unknown}" | tr -c 'A-Za-z0-9._-' '_')"
id="$(date -u +%Y%m%dT%H%M%SZ)-$version"
rel="/apps/releases/$id"
rm -rf "$rel.partial"
mkdir -p "$rel.partial/srv" "$rel.partial/hosts"
for app in site console ops checkout; do
  [ -s "/srv/owletly/$app/index.html" ] && [ -s "/etc/caddy/apps/$app/site.caddy" ] || {
    echo "stage: the image has no $app (/srv/owletly/$app, /etc/caddy/apps/$app)" >&2; exit 1; }
  cp -R "/srv/owletly/$app" "$rel.partial/srv/$app"
  cp -R "/etc/caddy/apps/$app" "$rel.partial/hosts/$app"
done
mv "$rel.partial" "$rel"
printf '%s\n' "$id" >/apps/staged.partial
mv /apps/staged.partial /apps/staged
echo "stage: release $id staged from the image's apps"
