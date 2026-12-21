# Event delivery

**What happens to delayed or duplicate messages?**

Delivery and business effects have different guarantees. Use this for asynchronous handoffs with independent consumers. Keep internal callbacks in the system design.

**Example.** Replaying the same payment event twice creates one accounting entry.

## Template

```markdown
---
id: event-delivery
schema: document
watches:
  paths:
    - "schemas/events/**"
    - "src/consumers/**"
---

# Event delivery for [scope]

[Owning team] maintains this contract for [consumers].

## Stream

Link [schema and compatibility rule]. Name the producer, consumers, partition key, ordering boundary and retention interval.

## Commit boundary

State when the producer publishes and the consumer acknowledges. Define the deduplication key, storage lifetime and atomic boundary with the business write.

## Replay safety

After [retry budget], isolate [message] at [destination]. Only [role] may replay within [window]. Verify [count and invariant] before resuming. Test a crash between write and acknowledgement.
```

Update the same document when ordering, retention or acknowledgement timing changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
