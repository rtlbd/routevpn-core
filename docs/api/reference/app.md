<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Mobile app

What the mobile apps need before anyone signs in.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/app/config` | [Supported builds of a mobile app](#supported-builds-of-a-mobile-app) |

## Supported builds of a mobile app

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
    "update_url": "https://play.google.com/store/apps/details?id=com.routevpn.app"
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
