<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# Plans

The public plan catalogue.

Conventions, authentication and how to run the examples: [the reference index](README.md).

| Method | Path | Summary |
|---|---|---|
| `GET` | `/api/v1/plans` | [List the plan catalogue](#list-the-plan-catalogue) |

## List the plan catalogue

`GET /api/v1/plans`

| | |
|---|---|
| Authentication | None (public) |
| Operation ID | `listCatalogue` |

Active, public plans, ordered for display. No authentication.

### Example request

```bash
curl -sS -X GET "$API/api/v1/plans"
```

### Example response

`200 OK` (`application/json`): The catalogue.

```json
{
  "data": [
    {
      "id": "0193a999-af8a-7d28-82bb-48d8ac1f8410",
      "code": "monthly",
      "name": "Monthly 2 devices",
      "description": "Monthly plan, 2 devices",
      "duration_days": 30,
      "device_limit": 2,
      "bandwidth_limit_bytes": 10737418240,
      "tier": "standard",
      "allowed_regions": [
        "sg"
      ],
      "prices": [
        {
          "currency": "USD",
          "amount_minor": 499
        }
      ]
    }
  ],
  "meta": {
    "request_id": "286a0563953b490715ac106be32fab1b",
    "pagination": {
      "next_cursor": "eyJpZCI6IjAxOTNiNGMyLTdkMTAtN2MzZS05YTUxLTNmMGU4ZDJiNmM0MSJ9",
      "limit": 20
    }
  }
}
```

