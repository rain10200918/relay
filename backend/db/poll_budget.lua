-- V3.1 查单。KEYS 顺序为账户分钟、Key分钟、Key秒、该Key和任务、账户冷却。
-- ARGV = take, 请求 UUID；或 block, Retry-After 毫秒。五键必须同槽、互异。
-- 结果 [是否准许, 最短等待毫秒, 瓶颈序号(6=重复调用)]。执行失败禁止出站。
if #KEYS~=5 or #ARGV~=2 then return redis.error_reply('poll args') end
local tag=string.match(KEYS[1],'{([^{}]+)}')
local seen={}
for i=1,5 do
  if not tag or tag~=string.match(KEYS[i],'{([^{}]+)}') or seen[KEYS[i]] then
     return redis.error_reply('poll keys')
  end
  seen[KEYS[i]]=true
end
local cool=redis.call('PTTL',KEYS[5])
if cool==-1 then return redis.error_reply('unbounded cooldown') end
if ARGV[1]=='block' then
  local ms=tonumber(ARGV[2])
  if not ms or ms<1 or ms~=math.floor(ms) or ms>9007199254740991 then
    return redis.error_reply('invalid cooldown')
  end
  if ms>cool then redis.call('SET',KEYS[5],'paused','PX',ms) end
  return {0,math.max(ms,cool),5}
end
-- peek checks the shared windows without reserving a permit. Only take authorizes a poll.
local peek=ARGV[1]=='peek'
if (not peek and ARGV[1]~='take') or string.len(ARGV[2])<1 or string.len(ARGV[2])>128 then
   return redis.error_reply('invalid poll permit')
end
if cool>=0 then return {0,math.max(1,cool),5} end
local t=redis.call('TIME')
local now=tonumber(t[1])*1000000+tonumber(t[2])
local windows={60000000,60000000,1000000,5000000}
local limits={120,60,10,1}
local wait,reason=0,0
for i=1,(peek and 3 or 4) do
  local k=KEYS[i]
  redis.call('ZREMRANGEBYSCORE',k,'-inf',now-windows[i])
  if not peek and redis.call('ZSCORE',k,ARGV[2]) then return {0,1,6} end
  local n=redis.call('ZCARD',k)
  if n>0 then
    local hi=redis.call('ZREVRANGE',k,0,0,'WITHSCORES')
    if tonumber(hi[2])>now then return redis.error_reply('clock regressed') end
  end
  if n>=limits[i] then
    local r=n-limits[i]
    local edge=redis.call('ZRANGE',k,r,r,'WITHSCORES')
    local need=math.ceil((tonumber(edge[2])+windows[i]-now)/1000)
    if need>wait then wait,reason=need,i end
  end
end
if wait>0 then return {0,wait,reason} end
if peek then return {1,0,0} end
for i=1,4 do
  redis.call('ZADD',KEYS[i],now,ARGV[2])
  redis.call('PEXPIRE',KEYS[i],windows[i]/1000+1000)
end
return {1,0,0}
