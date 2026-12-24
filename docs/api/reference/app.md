<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Mobile app

What the mobile apps need before anyone signs in.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/app/config` | [Supported builds of a mobile app, and its links and texts](#supported-builds-of-a-mobile-app-and-its-links-and-texts) |
| `GET` | `/api/v1/app/pages/{page}` | [The FAQ, privacy policy or terms of service](#the-faq-privacy-policy-or-terms-of-service) |

## Supported builds of a mobile app, and its links and texts

`GET /api/v1/app/config`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `appConfig` |

Public. A build older than `min_version_code` asks the user to
update; one older than `latest_version_code` may offer the update.
Version codes are the platform's build numbers (Android
`versionCode`); `0` means not set. Configured with
`APP_ANDROID_MIN_VERSION_CODE`, `APP_ANDROID_LATEST_VERSION_CODE` and
`APP_ANDROID_UPDATE_URL`.

`links` and `about` are what the app shows besides (renewal,
support, FAQ, privacy policy, terms, website, tagline, company):
administrators change them with `PUT /api/v1/admin/app-info`, so no
app release is needed (ADR-0038). Every key is always present; a
value not set is `null`, and the app hides that entry. Read per
request, given at most 2 seconds: if the stored values cannot be
read in time (or there is no stored record), the answer is still
`200` with the version fields, and `links` and `about` themselves
are `null`: "not available now", not "not set", so an app keeps
the values it stored from an earlier answer.

`login` is the notice and the banner of the app's login screen
(ADR-0050), set with the same endpoint; `null` as a whole means "not
available now", as for `links`. A notice or banner that has ended is
`null`. An older Core does not send `login`.

`home` is the banner of the app's main (VPN) screen (ADR-0051), with
the same rules as `login`; it is separate from the login screen's.
An older Core does not send `home`.

`pages` names the current version of each page the app shows itself
(ADR-0053): fetch `GET /api/v1/app/pages/{page}` when it differs from
the stored copy's `version`. `null` for a page that is not written;
`null` as a whole means "not available now". An older Core does not
send `pages`. For apps that do not know it, `links.faq`,
`links.privacy` and `links.terms` are the page's address on the
website once it is written, and the stored link until then.

`features.local_switching` is `true` when every account may switch
servers locally with `GET /api/v1/devices/{deviceID}/network`
(`VPN_FLEET_MODE=all`, ADR-0048). The answer is public and the same
for everyone, so it is `false` while the mode is `staff` even for
staff accounts: an app may still request the profile, which answers
`404` when the device has none.

`features.country_connect` is `true` when `POST /api/v1/vpn/connect`
accepts `country_code` (an older Core rejects the field with `422`).

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `platform` | query | enum: `android` | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/app/config?platform=android"
```

### Example response

`200 OK` (`application/json`): The supported builds.

```json
{
  "data": {
    "platform": "android",
    "min_version_code": 17,
    "latest_version_code": 18,
    "update_url": "https://play.google.com/store/apps/details?id=com.routevpn.app",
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
    "pages": {
      "faq": 4,
      "privacy": 2,
      "terms": 2
    },
    "features": {
      "local_switching": false,
      "country_connect": false
    }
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
| `422 Unprocessable Entity` | Request validation failed; see `details`. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).

## The FAQ, privacy policy or terms of service

`GET /api/v1/app/pages/{page}`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `appPage` |

Public. The texts the app and the website's public pages show
(ADR-0053). `version` is the one `GET /api/v1/app/config` names in
`pages`: an app keeps its copy until that number changes. `404` for
a page that is not written.

A title is one line. A text is plain, with line breaks; a line that
starts with `- ` is a bullet. Nothing in it is a link or markup.
A section has its title and its text in at least one language: show
the other language when the reader's is `null`.

### Parameters

| Name | In | Type | Required | Description |
|---|---|---|---|---|
| `page` | path | enum: `faq`, `privacy`, `terms` | yes |  |

### Example request

```bash
curl -sS -X GET "$API/api/v1/app/pages/faq"
```

### Example response

`200 OK` (`application/json`): The page.

```json
{
  "data": {
    "page": "faq",
    "version": 4,
    "updated_at": "2026-12-11T09:30:00Z",
    "sections": [
      {
        "title": {
          "en": "How many devices can I use?",
          "bn": "একসাথে কয়টা ডিভাইসে চলবে?"
        },
        "text": {
          "en": "As many as your plan includes.",
          "bn": "আপনার প্ল্যানে যতটা আছে।"
        }
      }
    ]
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
| `404 Not Found` | Resource or route not found. |

Error bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).
