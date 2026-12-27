---
status: accepted
---

# Webhooks are checked by the platform and become Runs

A webhook could be an ordinary HTTP function that checks the signature itself. Many forget to, or compare the body after it
was parsed, and a public function that does nothing wrong looks the same as one that does. So the trigger names the sender
and the variable with the secret, and Cactus checks the bytes before an instance starts. The function stays private.

The sender gets a 202 at once, and the function runs as a Run. Senders give up after seconds and try again for hours, which
functions that take long would suffer from. The id of the Run is made from that of the delivery, so sending it again
changes nothing, without a second place that remembers what came.

Cactus knows three ways to sign: GitHub, Stripe, and Standard Webhooks, which many others use. Another one is an HTTP
function with a raw request until it is worth adding.
