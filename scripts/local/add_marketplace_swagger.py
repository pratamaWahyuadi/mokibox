#!/usr/bin/env python3
"""Inject Marketplace v1 paths+schemas into swagger.json and drop the
production-specific Zitadel project audience URN (Zitadel already includes all
project app audiences by default, so the URN scope is unnecessary and
environment-specific)."""
import json, collections

P = "api-gateway/docs/swagger.json"
d = json.load(open(P), object_pairs_hook=collections.OrderedDict)

# --- 1. environment-independent OAuth scopes ---
# Only rewrite global security when generating marketplace paths into a
# spec that does not have them yet; an existing contract may carry other
# deliberate scopes and must be preserved.
if not any(p.startswith("/api/marketplace") for p in d["paths"]):
    urn = [s for s in d["components"]["securitySchemes"]["zitadelOAuth"]["flows"]["authorizationCode"]["scopes"] if s.startswith("urn:zitadel:")]
    for u in urn:
        del d["components"]["securitySchemes"]["zitadelOAuth"]["flows"]["authorizationCode"]["scopes"][u]
    d["security"] = [{"zitadelOAuth": ["openid", "profile", "email"]}]

S = d["components"]["schemas"]
def schema(name, obj):
    # Existing hand-tuned responses/schemas stay authoritative; this
    # script only fills in definitions that are not present yet.
    S.setdefault(name, obj)

def props(req, **kw):
    return {"type": "object", "required": req, "properties": kw}

def env(ref):
    return {"type": "object", "required": ["data"], "properties": {"data": ref}}

def page(ref):
    return {"type": "object", "required": ["data", "pagination"], "properties": {
        "data": {"type": "array", "items": ref},
        "pagination": {"type": "object", "required": ["next_cursor"], "properties": {"next_cursor": {"type": "string", "nullable": True}}}}}

def dataresp(ref, desc="OK"):
    return {"description": desc, "content": {"application/json": {"schema": ref}}}

def envelope_ref(name):
    return {"$ref": f"#/components/schemas/{name}"}

# --- 2. schemas ---
schema("MarketplaceCategory", props(["slug", "name", "sort_order"],
    slug={"type": "string"}, name={"type": "string"}, sort_order={"type": "integer"}))
schema("MarketplaceCategoryListData", env({"type": "array", "items": envelope_ref("MarketplaceCategory")}))
schema("MarketplaceSeller", props(["user_id", "username"],
    user_id={"type": "string", "format": "uuid"}, username={"type": "string"},
    display_name={"type": "string", "nullable": True}))
schema("MarketplaceCategoryObject", props(["slug", "name"], slug={"type": "string"}, name={"type": "string"}))
schema("MarketplaceImage", props(["id", "url", "sort_order", "is_cover"],
    id={"type": "string", "format": "uuid"}, url={"type": "string", "format": "uri"},
    sort_order={"type": "integer"}, is_cover={"type": "boolean"}))
schema("MarketplaceListing", props(
    ["id", "seller", "category", "title", "description", "price_idr", "city", "condition", "status", "images", "is_favorite", "created_at", "updated_at", "expires_at"],
    id={"type": "string", "format": "uuid"},
    seller=envelope_ref("MarketplaceSeller"),
    category=envelope_ref("MarketplaceCategoryObject"),
    title={"type": "string"}, description={"type": "string"},
    price_idr={"type": "integer", "format": "int64"}, city={"type": "string"},
    latitude={"type": "number", "nullable": True}, longitude={"type": "number", "nullable": True},
    distance_km={"type": "number", "nullable": True},
    condition={"type": "string", "enum": ["new", "like_new", "good", "fair"]},
    status={"type": "string", "enum": ["active", "sold", "archived"]},
    images={"type": "array", "items": envelope_ref("MarketplaceImage")},
    is_favorite={"type": "boolean"},
    created_at={"type": "string", "format": "date-time"},
    updated_at={"type": "string", "format": "date-time"},
    expires_at={"type": "string", "format": "date-time"}))
schema("MarketplaceListingData", env(envelope_ref("MarketplaceListing")))
schema("MarketplaceListingPage", page(envelope_ref("MarketplaceListing")))
schema("MarketplaceCreateRequest", props(["category", "title", "description", "price_idr", "city", "condition"],
    category={"type": "string", "enum": ["electronics", "vehicles", "home_living", "fashion", "sports_hobbies", "baby_kids", "books_media", "other"]},
    title={"type": "string", "maxLength": 120}, description={"type": "string", "maxLength": 5000},
    price_idr={"type": "integer", "format": "int64", "minimum": 1}, city={"type": "string", "maxLength": 100},
    condition={"type": "string", "enum": ["new", "like_new", "good", "fair"]},
    latitude={"type": "number"}, longitude={"type": "number"}))
schema("MarketplaceStatusRequest", props(["status"], status={"type": "string", "enum": ["active", "sold", "archived"]}))
schema("MarketplaceImageIntentRequest", props(["content_type", "size_bytes"],
    content_type={"type": "string", "enum": ["image/jpeg", "image/png", "image/webp"]},
    size_bytes={"type": "integer", "format": "int64", "minimum": 1, "maximum": 10485760}))
schema("MarketplaceImageIntentData", env(props(["upload_url", "http_method", "upload_headers", "image_id", "expires_at", "max_size_bytes"],
    upload_url={"type": "string", "format": "uri"}, http_method={"type": "string"},
    upload_headers={"type": "object", "additionalProperties": {"type": "string"}},
    image_id={"type": "string", "format": "uuid"}, expires_at={"type": "string", "format": "date-time"},
    max_size_bytes={"type": "integer", "format": "int64"})))
schema("MarketplaceReportRequest", props(["reason"],
    reason={"type": "string", "enum": ["scam", "prohibited", "misleading", "other"]},
    details={"type": "string", "maxLength": 1000}))
schema("MarketplaceContactData", env(props(["listing_id", "seller_user_id", "created"],
    listing_id={"type": "string", "format": "uuid"}, seller_user_id={"type": "string", "format": "uuid"},
    created={"type": "boolean"})))
schema("MarketplaceReport", props(["id", "listing_id", "reporter_user_id", "reason", "status"],
    id={"type": "string", "format": "uuid"}, listing_id={"type": "string", "format": "uuid"},
    reporter_user_id={"type": "string", "format": "uuid"}, reason={"type": "string"},
    details={"type": "string"},
    status={"type": "string", "enum": ["open", "dismissed", "resolved"],
            "description": "open = not reviewed; dismissed = reviewed, no action; resolved = moderator took action."},
    resolution={"type": "string", "nullable": True, "enum": ["dismissed", "resolved"],
                "description": "dismissed = report rejected; resolved = action taken. Uses the existing status column; moderator is from MARKETPLACE_MODERATOR_USER_IDS."},
    review_note={"type": "string"},
    reviewed_at={"type": "string", "format": "date-time", "nullable": True},
    created_at={"type": "string", "format": "date-time"}))
schema("MarketplaceReportPage", page(envelope_ref("MarketplaceReport")))
schema("MarketplaceReviewRequest", props(["resolution"],
    resolution={"type": "string", "enum": ["dismissed", "resolved"],
                "description": "dismissed = no action; resolved = action taken. No new status value or migration."},
    note={"type": "string", "maxLength": 1000}))

# --- 3. response shorthands ---
def R200(ref): return dataresp(ref, "OK")
def R201(ref): return dataresp(ref, "Created")
V = {"$ref": "#/components/responses/Validation"}
U = {"$ref": "#/components/responses/Unauthorized"}
I = {"$ref": "#/components/responses/Internal"}
N = {"$ref": "#/components/responses/NotFound"}
def responses(ok, *errs):
    r = dict(ok); [r.update(e) for e in errs]; return r
def err(*codes):
    generic = {
        "403": {"description": "Forbidden", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
        "404": {"description": "Not found", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
        "409": {"description": "Conflict", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
        "429": {"description": "Rate limited / quota exceeded", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
    }
    out = []
    for c in codes:
        if c in generic:
            out.append({c: generic[c]})
        else:
            out.append({c: {"400": V, "401": U, "500": I}[c]})
    return out

def op(tags, oid, summary, resp, params=None, body=None, errs=None):
    o = {"tags": tags, "operationId": oid, "summary": summary, "responses": responses(resp, *(errs or []))}
    if params: o["parameters"] = params
    if body: o["requestBody"] = {"required": True, "content": {"application/json": {"schema": body}}}
    return o

def pathparam(name, desc="Resource UUID"):
    return {"name": name, "in": "path", "required": True, "description": desc, "schema": {"type": "string", "format": "uuid"}}
def queryparam(name, typ="string", desc="", required=False):
    return {"name": name, "in": "query", "required": required, "description": desc, "schema": {"type": typ}}

T = ["Marketplace"]
paths = {}
paths["/api/marketplace/categories"] = {"get": op(T, "marketplaceCategories", "List the fixed marketplace category set.",
    {"200": R200(envelope_ref("MarketplaceCategoryListData"))}, errs=err("401", "500"))}
paths["/api/marketplace/listings"] = {
    "post": op(T, "marketplaceCreateListing", "Create an active listing (seller = caller).",
        {"201": R201(envelope_ref("MarketplaceListingData"))}, body=envelope_ref("MarketplaceCreateRequest"), errs=err("400", "401", "404", "500")),
    "get": op(T, "marketplaceBrowse", "Browse/search/filter active listings (keyset paginated).",
        {"200": R200(envelope_ref("MarketplaceListingPage"))},
        params=[queryparam("q"), queryparam("category"), queryparam("city"),
                queryparam("min_price_idr", "integer"), queryparam("max_price_idr", "integer"),
                queryparam("latitude", "number"), queryparam("longitude", "number"), queryparam("radius_km", "number"),
                queryparam("limit", "integer"), queryparam("cursor")], errs=err("400", "401", "500"))}
paths["/api/marketplace/listings/{id}"] = {
    "get": op(T, "marketplaceGetListing", "Read a public active/sold listing or own archived listing.",
        {"200": R200(envelope_ref("MarketplaceListingData"))}, params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "500")),
    "put": op(T, "marketplaceUpdateListing", "Replace editable fields (seller only).",
        {"200": R200(envelope_ref("MarketplaceListingData"))}, params=[pathparam("id", "Listing UUID")], body=envelope_ref("MarketplaceCreateRequest"), errs=err("400", "401", "404", "500")),
    "delete": op(T, "marketplaceDeleteListing", "Archive own listing (idempotent).",
        {"204": {"description": "Archived"}}, params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/listings/{id}/status"] = {"patch": op(T, "marketplaceUpdateStatus", "Set listing status active/sold/archived (seller only).",
    {"200": R200(envelope_ref("MarketplaceListingData"))}, params=[pathparam("id", "Listing UUID")], body=envelope_ref("MarketplaceStatusRequest"), errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/me/listings"] = {"get": op(T, "marketplaceMyListings", "List the caller's active/sold/archived listings.",
    {"200": R200(envelope_ref("MarketplaceListingPage"))}, params=[queryparam("status"), queryparam("limit", "integer"), queryparam("cursor")], errs=err("401", "500"))}
paths["/api/marketplace/users/{seller_user_id}/listings"] = {"get": op(T, "marketplaceSellerListings", "List a seller's public active listings.",
    {"200": R200(envelope_ref("MarketplaceListingPage"))}, params=[pathparam("seller_user_id", "Seller user UUID"), queryparam("limit", "integer"), queryparam("cursor")], errs=err("400", "401", "500"))}
paths["/api/marketplace/listings/{id}/images/upload-intent"] = {"post": op(T, "marketplaceImageIntent", "Create an owner-scoped photo upload intent (presigned PUT).",
    {"201": R201(envelope_ref("MarketplaceImageIntentData"))}, params=[pathparam("id", "Listing UUID")], body=envelope_ref("MarketplaceImageIntentRequest"), errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/listings/{id}/images/{image_id}/confirm"] = {"post": op(T, "marketplaceImageConfirm", "Validate uploaded bytes and publish the photo.",
    {"200": R200(envelope_ref("MarketplaceImage"))}, params=[pathparam("id", "Listing UUID"), pathparam("image_id", "Image UUID")], errs=err("400", "401", "404", "409", "500"))}
paths["/api/marketplace/listings/{id}/images/{image_id}"] = {"delete": op(T, "marketplaceImageDelete", "Remove own photo and enqueue R2 cleanup.",
    {"204": {"description": "Deleted"}}, params=[pathparam("id", "Listing UUID"), pathparam("image_id", "Image UUID")], errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/listings/{id}/images/{image_id}/cover"] = {"post": op(T, "marketplaceImageCover", "Set a photo as the listing cover.",
    {"200": R200(envelope_ref("MarketplaceImage"))}, params=[pathparam("id", "Listing UUID"), pathparam("image_id", "Image UUID")], errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/listings/{id}/favorite"] = {
    "post": op(T, "marketplaceFavorite", "Save an active listing (idempotent).",
        {"200": dataresp(env(envelope_ref("MarketplaceListing")), "Favorited")}, params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "500")),
    "delete": op(T, "marketplaceUnfavorite", "Unsave a listing (idempotent).",
        {"204": {"description": "Unfavorited"}}, params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/me/favorites"] = {"get": op(T, "marketplaceMyFavorites", "List the caller's saved active listings.",
    {"200": R200(envelope_ref("MarketplaceListingPage"))}, params=[queryparam("limit", "integer"), queryparam("cursor")], errs=err("401", "500"))}
paths["/api/marketplace/listings/{id}/report"] = {"post": op(T, "marketplaceReport", "Record one report per caller/listing.",
    {"201": R201(env(envelope_ref("MarketplaceReport")))}, params=[pathparam("id", "Listing UUID")], body=envelope_ref("MarketplaceReportRequest"), errs=err("400", "401", "404", "409", "500"))}
paths["/api/marketplace/listings/{id}/contact"] = {
    "post": op(T, "marketplaceContact", "Create/reuse/renew a buyer-to-seller DM permission grant.",
        {"200": R200(envelope_ref("MarketplaceContactData")), "201": R201(envelope_ref("MarketplaceContactData"))}, params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "429", "500")),
    "delete": op(T, "marketplaceContactRevoke", "Revoke own contact grant; purge pair inbox if no other authorization remains.",
        {"200": dataresp(env(props([], listing_id={"type": "string", "format": "uuid"},
                                   revoked={"type": "boolean"})),
                         "Grant revoked; revoked reports whether an active grant was removed.")},
        params=[pathparam("id", "Listing UUID")], errs=err("400", "401", "404", "500"))}
paths["/api/marketplace/moderation/reports"] = {"get": op(T, "marketplaceListReports", "List reports for moderation (moderator only).",
    {"200": R200(envelope_ref("MarketplaceReportPage"))}, params=[queryparam("status"), queryparam("limit", "integer"), queryparam("cursor")], errs=err("401", "403", "500"))}
paths["/api/marketplace/moderation/reports/{id}/review"] = {"post": op(T, "marketplaceReviewReport", "Review a report (moderator only).",
    {"200": R200(env(envelope_ref("MarketplaceReport")))}, params=[pathparam("id", "Report UUID")], body=envelope_ref("MarketplaceReviewRequest"), errs=err("400", "401", "403", "404", "500"))}

# Patch the moderation contract on both fresh and already-generated specs.
# D3: use the existing status column; "dismissed" = no action,
# "resolved" = action taken, reviewer comes from the moderator env list.
S["MarketplaceReport"]["properties"]["status"] = {
    "type": "string", "enum": ["open", "dismissed", "resolved"],
    "description": "open = not reviewed; dismissed = reviewed, no action; resolved = moderator took action."}
S["MarketplaceReport"]["properties"]["resolution"] = {
    "type": "string", "nullable": True, "enum": ["dismissed", "resolved"],
    "description": "dismissed = report rejected; resolved = action taken. Uses the existing status column; moderator is from MARKETPLACE_MODERATOR_USER_IDS."}
S["MarketplaceReviewRequest"] = props(["resolution"],
    resolution={"type": "string", "enum": ["dismissed", "resolved"],
                "description": "dismissed = no action; resolved = action taken. No new status value or migration."},
    note={"type": "string", "maxLength": 1000})

for p, ops in paths.items():
    d["paths"].setdefault(p, ops)

with open(P, "w") as f:
    json.dump(d, f, indent=2, ensure_ascii=False)
    f.write("\n")
print("marketplace paths now:", sum(1 for p in d["paths"] if "marketplace" in p))
print("total paths:", len(d["paths"]))
