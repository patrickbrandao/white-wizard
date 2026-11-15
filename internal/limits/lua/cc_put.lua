-- cc_put: CachedContentPut with the cap per owner (cache/valkey/README.md
-- 2.6, ADR 0077 item 16).
-- KEYS: idx (zset name -> expiry ms), entry hash.
-- ARGV: now_ms, max, name, exp_ms, model, disp, toks, ct, ut, exp_ns, body.
-- Reply: 1 written, 0 refused (the owner holds max live entries and name is
-- new; nothing is written).
local now, max, name, exp = n(ARGV[1]), n(ARGV[2]), ARGV[3], n(ARGV[4])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if not redis.call('ZSCORE', KEYS[1], name) and redis.call('ZCARD', KEYS[1]) >= max then
  return 0
end
redis.call('HSET', KEYS[2], 'model', ARGV[5], 'disp', ARGV[6], 'toks', ARGV[7],
  'ct', ARGV[8], 'ut', ARGV[9], 'exp', ARGV[10], 'body', ARGV[11])
redis.call('PEXPIREAT', KEYS[2], exp)
redis.call('ZADD', KEYS[1], exp, name)
redis.call('PEXPIREAT', KEYS[1], exp, 'NX')
redis.call('PEXPIREAT', KEYS[1], exp, 'GT')
return 1
