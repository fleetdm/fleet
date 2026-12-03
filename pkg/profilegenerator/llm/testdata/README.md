# Recorded provider responses

`openai/` holds responses recorded from the OpenAI API on 2026-12-03, named for their HTTP status. Response IDs,
timestamps, and billing fields were removed. The invalid-key responses used a made-up key.

Responses that can't be triggered on demand (no credits, spend limits, rate limits, overload, restricted keys) are
written inline in the tests from the providers' error documentation:

- https://developers.openai.com/api/docs/guides/error-codes
- https://platform.claude.com/docs/en/api/errors
