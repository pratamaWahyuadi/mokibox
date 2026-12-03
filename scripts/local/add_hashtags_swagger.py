#!/usr/bin/env python3
"""Inject the hashtag read endpoints (issue #110) into api-gateway/docs/swagger.json.

The spec is JSON, so it is generated from this script rather than edited by
hand. Running the script twice is a no-op.
"""
import collections
import json

P = "api-gateway/docs/swagger.json"
O = collections.OrderedDict

with open(P, encoding="utf-8") as f:
    doc = json.load(f, object_pairs_hook=O)

# --- tag ---------------------------------------------------------------
if not any(t["name"] == "Hashtags" for t in doc["tags"]):
    doc["tags"].append(O([
        ("name", "Hashtags"),
        ("description", "Hashtag read surface (auth OPTIONAL). Every route returns 404 NOT_FOUND while HASHTAGS_ENABLED=false."),
    ]))

# --- VideoObject.hashtags ----------------------------------------------
video = doc["components"]["schemas"]["VideoObject"]
video["properties"]["hashtags"] = O([
    ("type", "array"),
    ("items", O([("type", "string")])),
    ("description", "Canonical (lowercase, '#'-less) hashtag names linked to the video. Always an array; empty when none."),
])
if "hashtags" not in video["required"]:
    video["required"].append("hashtags")

# --- schemas -----------------------------------------------------------
schemas = doc["components"]["schemas"]
schemas["HashtagSummary"] = O([
    ("type", "object"),
    ("description", "A canonical hashtag with the number of videos visible to the caller."),
    ("additionalProperties", False),
    ("properties", O([
        ("name", O([("type", "string"), ("description", "Lowercase, without '#'; 1-100 letters, digits or underscores.")])),
        ("videos_count", O([("type", "integer"), ("format", "int64"), ("minimum", 0)])),
    ])),
    ("required", ["name", "videos_count"]),
])

def envelope(desc, item_ref, paged):
    return O([
        ("type", "object"),
        ("description", desc),
        ("additionalProperties", False),
        ("properties", O([
            ("data", O([("type", "array"), ("items", O([("$ref", item_ref)]))])),
            ("pagination", O([
                ("type", "object"),
                ("properties", O([("next_cursor", O([("type", "string"), ("nullable", True)]))])),
                ("required", ["next_cursor"]),
            ])),
        ])),
        ("required", ["data", "pagination"]),
    ])

schemas["HashtagListPage"] = envelope(
    "shared.RespondList shape: {\"data\": [HashtagSummary...], \"pagination\": {\"next_cursor\": null}}. next_cursor is always null (not cursor-paginated).",
    "#/components/schemas/HashtagSummary", False)
schemas["HashtagVideosPage"] = envelope(
    "shared.RespondList shape: {\"data\": [VideoObject...], \"pagination\": {\"next_cursor\": \"<opaque>\"|null}}. next_cursor is emitted only on full pages.",
    "#/components/schemas/VideoObject", True)
schemas["HashtagResponse"] = O([
    ("type", "object"),
    ("description", "shared.RespondOK shape: {\"data\": HashtagSummary}."),
    ("additionalProperties", False),
    ("properties", O([("data", O([("$ref", "#/components/schemas/HashtagSummary")]))])),
    ("required", ["data"]),
])

# --- parameters --------------------------------------------------------
params = doc["components"]["parameters"]
params["HashtagName"] = O([
    ("name", "name"), ("in", "path"), ("required", True),
    ("description", "Hashtag name without '#'; trimmed and lowercased server-side; 1-100 letters, digits or underscores."),
    ("schema", O([("type", "string"), ("minLength", 1), ("maxLength", 100)])),
])
params["HashtagSearchQ"] = O([
    ("name", "q"), ("in", "query"), ("required", False),
    ("description", "Hashtag prefix (without '#'); trimmed and lowercased. Empty, over-long or containing non-tag characters yields an empty list (never 400), so autocomplete does not error while typing."),
    ("schema", O([("type", "string"), ("maxLength", 100)])),
])

# --- paths -------------------------------------------------------------
OPT_AUTH = [O(), O([("bearerAuth", [])]), O([("zitadelOAuth", [])])]

def ref(kind, name):
    return O([("$ref", "#/components/%s/%s" % (kind, name))])

def ok(desc, schema):
    return O([("description", desc), ("content", O([("application/json", O([("schema", ref("schemas", schema))]))]))])

DISABLED = " Returns 404 NOT_FOUND when HASHTAGS_ENABLED=false."
AUTH = " Auth is OPTIONAL: anonymous callers see public videos only; a valid Bearer token additionally counts/lists the viewer's own videos and private accounts they follow."

def op(op_id, summary, desc, params_, responses):
    return O([("get", O([
        ("tags", ["Hashtags"]),
        ("operationId", op_id),
        ("summary", summary),
        ("description", desc),
        ("security", OPT_AUTH),
        ("parameters", params_),
        ("responses", responses),
    ]))])

paths = doc["paths"]
paths["/api/hashtags/search"] = op(
    "searchHashtags",
    "Autocomplete hashtags by prefix, ordered by visible video count.",
    "Prefix match on the canonical name; LIKE wildcards are escaped." + AUTH + DISABLED,
    [ref("parameters", "HashtagSearchQ"), ref("parameters", "Limit")],
    O([
        ("200", ok("Page envelope: data = [HashtagSummary]; pagination.next_cursor is always null.", "HashtagListPage")),
        ("400", ref("responses", "Validation")),
        ("404", ref("responses", "NotFound")),
        ("429", ref("responses", "RateLimited")),
    ]))
paths["/api/hashtags/trending"] = op(
    "getTrendingHashtags",
    "Top hashtags by visible video count in the last 24 hours.",
    "Cached for 60 seconds per viewer scope." + AUTH + DISABLED,
    [ref("parameters", "Limit")],
    O([
        ("200", ok("Page envelope: data = [HashtagSummary]; pagination.next_cursor is always null.", "HashtagListPage")),
        ("400", ref("responses", "Validation")),
        ("404", ref("responses", "NotFound")),
        ("429", ref("responses", "RateLimited")),
    ]))
paths["/api/hashtags/{name}"] = op(
    "getHashtag",
    "Hashtag metadata: canonical name and number of visible videos.",
    "404 also when the tag does not exist. videos_count is cached for 60 seconds per viewer scope." + AUTH + DISABLED,
    [ref("parameters", "HashtagName")],
    O([
        ("200", ok("{data: HashtagSummary}", "HashtagResponse")),
        ("400", ref("responses", "Validation")),
        ("404", ref("responses", "NotFound")),
        ("429", ref("responses", "RateLimited")),
    ]))
paths["/api/hashtags/{name}/videos"] = op(
    "listHashtagVideos",
    "Cursor-paginated videos linked to the hashtag, newest first.",
    "Ordered by (created_at DESC, id DESC); cursor is base64url of `<RFC3339Nano>|<uuid>`; a next_cursor is emitted only on full pages. Each VideoObject carries an always-array `hashtags`." + AUTH + DISABLED,
    [ref("parameters", "HashtagName"), ref("parameters", "Limit"), ref("parameters", "Cursor")],
    O([
        ("200", ok("Page envelope: data = [VideoObject]", "HashtagVideosPage")),
        ("400", ref("responses", "Validation")),
        ("404", ref("responses", "NotFound")),
        ("429", ref("responses", "RateLimited")),
    ]))

with open(P, "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2, ensure_ascii=False)
    f.write("\n")
