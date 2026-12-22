#!/usr/bin/env python3
"""Deletes old version tags of a Docker Hub repository, keeping the newest ones.

Only tags that look like a version (1.2.3) are considered; others, such as
"latest", are never deleted. Tags given with --protect are kept as well.

  python3 build/cleanup-tags.py zorotonet/simple-web-go --keep 8 --dry-run

Deleting needs DOCKERHUB_USERNAME and DOCKERHUB_TOKEN in the environment: a
personal access token with the Read, Write, Delete permission. Listing does not,
because the repository is public.

Docker Hub has no documented call that deletes a tag, so the script first tries
the call that Docker Hub's own page uses, then falls back to deleting the image
manifest by digest through the registry API, which is documented.
"""
import argparse
import base64
import json
import os
import re
import sys
import urllib.error
import urllib.request

HUB = "https://hub.docker.com"
REGISTRY = "https://registry-1.docker.io"
VERSION = re.compile(r"^\d+\.\d+\.\d+$")
MANIFEST_TYPES = ", ".join([
    "application/vnd.oci.image.index.v1+json",
    "application/vnd.docker.distribution.manifest.list.v2+json",
    "application/vnd.oci.image.manifest.v1+json",
    "application/vnd.docker.distribution.manifest.v2+json",
])


def request(method, url, headers=None, body=None):
    """Returns (status, headers, body) without raising on HTTP errors."""
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers=headers or {})
    if data is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return resp.status, resp.headers, resp.read()
    except urllib.error.HTTPError as err:
        return err.code, err.headers, err.read()


def list_tags(namespace, repo):
    url = f"{HUB}/v2/namespaces/{namespace}/repositories/{repo}/tags?page_size=100"
    names = []
    while url:
        status, _, body = request("GET", url)
        if status != 200:
            sys.exit(f"listing tags failed: HTTP {status} {body[:200]!r}")
        page = json.loads(body)
        names += [t["name"] for t in page["results"]]
        url = page.get("next")
    return names


def hub_token(user, secret):
    status, _, body = request("POST", f"{HUB}/v2/auth/token",
                              body={"identifier": user, "secret": secret})
    if status != 200:
        sys.exit(f"Docker Hub sign-in failed: HTTP {status} {body[:200]!r}")
    return json.loads(body)["access_token"]


def registry_token(user, secret, namespace, repo):
    scope = f"repository:{namespace}/{repo}:pull,push,delete"
    url = f"https://auth.docker.io/token?service=registry.docker.io&scope={scope}"
    basic = base64.b64encode(f"{user}:{secret}".encode()).decode()
    status, _, body = request("GET", url, {"Authorization": f"Basic {basic}"})
    if status != 200:
        sys.exit(f"registry sign-in failed: HTTP {status} {body[:200]!r}")
    return json.loads(body)["token"]


def delete_tag(namespace, repo, tag, hub, registry):
    url = f"{HUB}/v2/repositories/{namespace}/{repo}/tags/{tag}/"
    status, _, _ = request("DELETE", url, {"Authorization": f"Bearer {hub}"})
    if status in (200, 202, 204):
        return "deleted"
    hub_status = status

    auth = {"Authorization": f"Bearer {registry}"}
    manifest = f"{REGISTRY}/v2/{namespace}/{repo}/manifests"
    status, headers, _ = request("HEAD", f"{manifest}/{tag}", {**auth, "Accept": MANIFEST_TYPES})
    digest = headers.get("Docker-Content-Digest") if status == 200 else None
    if not digest:
        return f"failed: hub HTTP {hub_status}, digest lookup HTTP {status}"
    status, _, body = request("DELETE", f"{manifest}/{digest}", auth)
    if status in (200, 202):
        return f"deleted manifest {digest}"
    return f"failed: hub HTTP {hub_status}, registry HTTP {status} {body[:200]!r}"


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("repository", help="namespace/name, e.g. zorotonet/simple-web-go")
    parser.add_argument("--keep", type=int, default=8, help="newest versions to keep (default 8)")
    parser.add_argument("--protect", action="append", default=[], help="a tag never to delete; repeatable")
    parser.add_argument("--dry-run", action="store_true", help="only print what would be deleted")
    args = parser.parse_args()
    if args.keep < 1:
        sys.exit("--keep must be at least 1")
    namespace, repo = args.repository.split("/", 1)

    tags = list_tags(namespace, repo)
    versions = sorted((t for t in tags if VERSION.match(t)),
                      key=lambda t: tuple(int(n) for n in t.split(".")), reverse=True)
    old = [t for t in versions[args.keep:] if t not in args.protect]
    print(f"{len(tags)} tags, {len(versions)} versions; keeping {', '.join(versions[:args.keep]) or 'none'}")
    if args.protect:
        print(f"protected: {', '.join(args.protect)}")
    if not old:
        print("nothing to delete")
        return
    if args.dry_run:
        print(f"would delete: {', '.join(old)}")
        return

    user, secret = os.environ.get("DOCKERHUB_USERNAME"), os.environ.get("DOCKERHUB_TOKEN")
    if not user or not secret:
        sys.exit("set DOCKERHUB_USERNAME and DOCKERHUB_TOKEN to delete")
    hub = hub_token(user, secret)
    registry = registry_token(user, secret, namespace, repo)
    failed = 0
    for tag in old:
        result = delete_tag(namespace, repo, tag, hub, registry)
        print(f"{tag}: {result}")
        failed += result.startswith("failed")
    if failed:
        sys.exit(f"{failed} of {len(old)} tags were not deleted")


if __name__ == "__main__":
    main()
