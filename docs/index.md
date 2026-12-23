# Njalla Provider

The [Njalla][] provider is used to interact with some of the resources
supported by the [official Njalla API][Njalla API]. The provider needs to be
configured with the proper credentials before it can be used.

Use the navigation to the left to read about the available resources.

## Example Usage

```hcl
# Configure the Njalla provider
terraform {
  required_providers {
    njalla = {
      source = "Sighery/njalla"
      version = "~> 0.10.0"
    }
  }
}

# Create a TXT Record
resource njalla_record_txt example-txt {
  domain = "example.com"
  name = "example-name"
  ttl = 10800
  content = "example-content"
}
```

## Authentication

The Njalla provider offers a flexible means of providing the API token for
authentication, the following methods are supported, in this order, and
explained below:

* Static credentials
* Environment variables

### Static Credentials

!> **Warning** Hard-coding credentials into any Terraform configuration is
not recommended, and risks secret leakage should this file ever be committed
to a public version control system.

Static credentials can be provided by adding an `api_token` in-line in the
Njalla provider block:

```hcl
provider njalla {
  api_token = "my-api-token"
}
```

### Environment Variables

You can provide the API token via the `NJALLA_API_TOKEN` environment variable.

```hcl
provider njalla {}
```

Usage:

```sh
$ export NJALLA_API_TOKEN='my-api-token'
```

## Argument Reference

* `api_token` - (Optional) This is the Njalla API token. It must be provided,
  but it can also be sourced from the `NJALLA_API_TOKEN` environment variable.

## Rate Limiting

The Njalla API is rate limited. When too many requests are sent at once it
answers with an HTML `429 Too Many Requests` page instead of JSON. This is
common during `terraform plan` with many records, since Terraform refreshes
up to 10 resources in parallel.

The provider handles this automatically:

* At most 4 API requests are in flight at the same time.
* Requests that get a `429`, a `5xx`, or a non-JSON response are retried up
  to 8 times with exponential backoff (honouring `Retry-After` when present).
* If all retries fail, the error includes the HTTP status and the start of
  the response body, instead of
  `invalid character '<' looking for beginning of value`.

If you still hit rate limits on very large configurations, lower Terraform's
parallelism, for example `terraform plan -parallelism=2`.

## Limitations

This provider only offers as much as it is implemented in the [gonjalla][]
package. That means only _some_ DNS resources are implemented. And most other
operations by the API are not implemented.

[Njalla]: https://njal.la
[Njalla API]: https://njal.la/api/
[gonjalla]: https://github.com/Sighery/gonjalla
