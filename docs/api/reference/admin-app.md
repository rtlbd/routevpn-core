<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Admin: mobile app

The links and texts the mobile apps show (ADR-0038).

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/admin/app-info` | [The links and texts the mobile apps show](#the-links-and-texts-the-mobile-apps-show) |
| `PUT` | `/api/v1/admin/app-info` | [Change the links and texts the mobile apps show](#change-the-links-and-texts-the-mobile-apps-show) |

## The links and texts the mobile apps show

`GET /api/v1/admin/app-info`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `app:read` |
| Operation ID | `adminGetAppInfo` |

Permission: `app:read`. The links and texts `GET /api/v1/app/config`
serves to the mobile apps (ADR-0038), the record's `generation`, and
who changed it last. A value not set is `null`.

### Example request

```bash
curl -sS -X GET "$API/api/v1/admin/app-info" \
  -H "Authorization: Bearer $TOKEN"
```

### Example response

`200 OK` (`application/json`): The links and texts the mobile apps show.

```json
{
  "data": {
    "links": {
      "renew": "https://routevpn.example/renew",
      "support": "https://routevpn.example/support",
      "faq": "https://routevpn.example/faq",
      "privacy": "https://routevpn.example/privacy",
      "terms": "https://routevpn.example/terms",
      "website": "https://routevpn.example/"
    },
    "about": {
      "tagline": {
        "en": "Fast and private internet, wherever you are",
        "bn": "যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"
      },
      "company": "Route Technologies"
    },
    "login": {
      "notice": {
        "text": {
          "en": "Maintenance tonight, 2–3 AM",
          "bn": "আজ রাত ২টা–৩টা মেইনটেন্যান্স"
        },
        "url": null,
        "ends_at": "2026-12-24T21:00:00Z"
      },
      "banner": {
        "style": "offer",
        "icon": "moon",
        "country_code": null,
        "title": {
          "en": "Eid offer",
          "bn": "ঈদ অফার"
        },
        "text": {
          "en": "20% off all plans",
          "bn": "সব প্ল্যানে ২০% ছাড়"
        },
        "url": "https://routevpn.example/eid",
        "ends_at": "2027-03-21T18:00:00Z"
      }
    },
    "home": {
      "banner": {
        "style": "offer",
        "icon": "moon",
        "country_code": null,
        "title": {
          "en": "Eid offer",
          "bn": "ঈদ অফার"
        },
        "text": {
          "en": "20% off all plans",
          "bn": "সব প্ল্যানে ২০% ছাড়"
        },
        "url": "https://routevpn.example/eid",
        "ends_at": "2027-03-21T18:00:00Z"
      }
    },
    "generation": 3,
    "updated_at": "2026-12-11T09:30:00Z",
    "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## Change the links and texts the mobile apps show

`PUT /api/v1/admin/app-info`

| | |
|---|---|
| Authentication | Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements)) |
| Permission | `app:write` |
| Operation ID | `adminSaveAppInfo` |

Permission: `app:write`. Replaces every link and text: send all of
them, `null` (or an empty string) for one that is not set. Apps
read the new values the next time they ask for
`GET /api/v1/app/config`; no release is needed.

Values are trimmed, then checked:
- a link is an absolute `https://` URL without a user name or
  password, in printable ASCII without a backslash (percent-encode
  anything else), at most 2048 bytes; its host is a domain name
  (dot-separated labels of 1 to 63 letters, digits, `-` and `_`, at
  most 253 bytes, the last not a number; an internationalised name
  in its `xn--` form) or an IP address (IPv6 in brackets), and its
  port, if any, is from 1 to 65535;
- `about.tagline.en`, `about.tagline.bn` (at most 160 characters)
  and `about.company` (at most 100) are one line of valid UTF-8
  without control or format characters, except the zero-width
  joiner and non-joiner (U+200D, U+200C) that Bengali needs.
  Characters are Unicode code points.

`login` is the notice (one line at the top, for maintenance or an
outage) and the banner (above the version, for an offer or news) of
the app's login screen (ADR-0050). It is optional: left out, the
stored ones stay. When it is sent, both members are required, `null`
for none. A notice needs its text and a banner its title in at least
one language; texts follow the rules above, at most 60 characters
(30 for a banner's title). From `ends_at` on, the apps no longer show
it; a time in the past is accepted.

`home` is the banner of the app's main (VPN) screen (ADR-0051), below
the plan. It is optional like `login`: left out, the stored one stays;
when it is sent, `banner` is required, `null` for none. The rules are
those of the login screen's banner.

Failures answer `422` with one entry in `details` per field
(`links.privacy`, `about.tagline.bn`, `login.banner.title`, ...).

`base_generation` is the `generation` the edit started from: if
someone saved in the meantime, `409` and nothing is written. Saving
the current values again changes nothing (same generation, no audit
entry). A change is audited as `admin.app_info_changed` with the new
generation and the names of the changed fields.

### Request body

| Field | Type | Required | Description |
|---|---|---|---|
| `base_generation` | integer (int64) | yes | The `generation` of the values the edit started from (as `GET` returned it). |
| `links` | AppLinks | yes | Links the mobile apps open. Each is an absolute `https://` URL (printable ASCII, at most 2048 bytes, no user name or password), or `null` when not set: the app then hides the entry. Every key is always present. |
| `about` | AppAbout | yes | Texts the mobile apps show about the service. Every key is always present. |
| `login` | AppLoginInput | no | The notice and the banner to store; `null` removes one. |
| `home` | AppHomeInput | no | The main screen's banner to store; `null` removes it. |

### Example request

```bash
curl -sS -X PUT "$API/api/v1/admin/app-info" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
  "base_generation": 2,
  "links": {
    "renew": "https://routevpn.example/renew",
    "support": "https://routevpn.example/support",
    "faq": "https://routevpn.example/faq",
    "privacy": "https://routevpn.example/privacy",
    "terms": "https://routevpn.example/terms",
    "website": "https://routevpn.example/"
  },
  "about": {
    "tagline": {
      "en": "Fast and private internet, wherever you are",
      "bn": "যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"
    },
    "company": "Route Technologies"
  },
  "login": {
    "notice": {
      "text": {
        "en": "Maintenance tonight, 2–3 AM",
        "bn": "আজ রাত ২টা–৩টা মেইনটেন্যান্স"
      },
      "url": null,
      "ends_at": "2026-12-24T21:00:00Z"
    },
    "banner": {
      "style": "offer",
      "icon": "moon",
      "country_code": null,
      "title": {
        "en": "Eid offer",
        "bn": "ঈদ অফার"
      },
      "text": {
        "en": "20% off all plans",
        "bn": "সব প্ল্যানে ২০% ছাড়"
      },
      "url": "https://routevpn.example/eid",
      "ends_at": "2027-03-21T18:00:00Z"
    }
  },
  "home": {
    "banner": {
      "style": "offer",
      "icon": "moon",
      "country_code": null,
      "title": {
        "en": "Eid offer",
        "bn": "ঈদ অফার"
      },
      "text": {
        "en": "20% off all plans",
        "bn": "সব প্ল্যানে ২০% ছাড়"
      },
      "url": "https://routevpn.example/eid",
      "ends_at": "2027-03-21T18:00:00Z"
    }
  }
}'
```

### Example response

`200 OK` (`application/json`): The links and texts the mobile apps show.

```json
{
  "data": {
    "links": {
      "renew": "https://routevpn.example/renew",
      "support": "https://routevpn.example/support",
      "faq": "https://routevpn.example/faq",
      "privacy": "https://routevpn.example/privacy",
      "terms": "https://routevpn.example/terms",
      "website": "https://routevpn.example/"
    },
    "about": {
      "tagline": {
        "en": "Fast and private internet, wherever you are",
        "bn": "যেখানেই থাকুন, দ্রুত ও নিরাপদ ইন্টারনেট"
      },
      "company": "Route Technologies"
    },
    "login": {
      "notice": {
        "text": {
          "en": "Maintenance tonight, 2–3 AM",
          "bn": "আজ রাত ২টা–৩টা মেইনটেন্যান্স"
        },
        "url": null,
        "ends_at": "2026-12-24T21:00:00Z"
      },
      "banner": {
        "style": "offer",
        "icon": "moon",
        "country_code": null,
        "title": {
          "en": "Eid offer",
          "bn": "ঈদ অফার"
        },
        "text": {
          "en": "20% off all plans",
          "bn": "সব প্ল্যানে ২০% ছাড়"
        },
        "url": "https://routevpn.example/eid",
        "ends_at": "2027-03-21T18:00:00Z"
      }
    },
    "home": {
      "banner": {
        "style": "offer",
        "icon": "moon",
        "country_code": null,
        "title": {
          "en": "Eid offer",
          "bn": "ঈদ অফার"
        },
        "text": {
          "en": "20% off all plans",
          "bn": "সব প্ল্যানে ২০% ছাড়"
        },
        "url": "https://routevpn.example/eid",
        "ends_at": "2027-03-21T18:00:00Z"
      }
    },
    "generation": 3,
    "updated_at": "2026-12-11T09:30:00Z",
    "updated_by": "019348eb-d0f3-7b77-8316-a4a1330328f6"
  },
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

### Errors

| Status | When |
|---|---|
| `400 Bad Request` | Malformed request. |
| `401 Unauthorized` | Missing, expired or invalid access token. |
| `403 Forbidden` | `mfa_enrollment_required` (enable two-factor authentication first) or `forbidden` (missing permission, action on your own account, or a target more privileged than you). |
| `409 Conflict` | The request conflicts with the current state (`conflict`). |
| `415 Unsupported Media Type` | Content-Type is not application/json. |
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
