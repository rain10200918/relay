"""只在 run_checks.sh 提供的私有 Redis 套接字运行，不访问任何商业 API。"""
from pathlib import Path
import subprocess
import sys
import uuid
from concurrent.futures import ThreadPoolExecutor

sock = Path(sys.argv[1])
if not sock.is_socket():
    raise ValueError("private test socket required")
script = Path(__file__).resolve().parent.parent/"db"/"poll_budget.lua"
def command(*args):
    return subprocess.check_output(["redis-cli","-s",str(sock),"-e","--raw",*args],text=True).splitlines()

def keys(scope, key="a", task="1"):
    tag = "poll:{" + scope + "}:"
    return [tag+x for x in ("all",key+":min",key+":sec",key+":task:"+task,"pause")]

def gate(ks, verb="take", arg=None):
    return tuple(map(int,command("--eval", str(script),*ks,",",verb,arg or str(uuid.uuid4()))))

def seed(k, n):
    # 预填充本次窗口，避免 120 次子进程调度时间影响秒级断言。
    sec, usec=map(int,command("TIME"))
    args=[x for i in range(n) for x in (str(sec*1000000+usec), "seed"+str(i))]
    command("ZADD",k,*args)
    command("PEXPIRE",k,"61000")

s=str(uuid.uuid4())
k=keys(s)
assert gate(k,arg="repeat")== (1,0,0)
assert gate(k,arg="repeat")[2]==6
assert gate(k)[2]==4 and command("ZCARD",k[0])==["1"]
assert gate(keys(s,"b"))[0]==1
assert gate(k,"block","22000")[1]==22000
assert gate(k,"block","100")[1]>100
assert gate(keys(s,"b","2"))[2]==5
assert command("ZCARD",k[0])==["2"]
for i,n in [(1,60),(2,10)]:
    k=keys(str(uuid.uuid4()))
    seed(k[i],n)
    code,delay,reason=gate(k)
    assert code==0 and delay>0 and reason==i+1
    assert command("ZCARD",k[0])==["0"]
s=str(uuid.uuid4())
seed(keys(s)[0],117)
with ThreadPoolExecutor(max_workers=8) as pool:
    res=list(pool.map(lambda i:gate(keys(s,str(i))),range(16)))
assert sum(x[0] for x in res)==3 and sum(x[2]==1 for x in res)==13
assert command("ZCARD",keys(s)[0])==["120"]
print("PASS Redis 多副本抢查单，剩 3 个额度时 16 个请求恰好放行 3 个；四窗、去重、429 最长冷却和拒绝不扣额通过")

# Advisory checks must not use any poll permits or override the per-task window.
k=keys(str(uuid.uuid4()))
for _ in range(4):
    assert gate(k,"peek")== (1,0,0)
assert [command("ZCARD",key) for key in k[:4]]==[["0"]]*4
assert gate(k)==(1,0,0) and gate(k,"peek")== (1,0,0) and gate(k)[2]==4
for index,limit in [(0,120),(1,60),(2,10)]:
    k=keys(str(uuid.uuid4()))
    seed(k[index],limit)
    assert gate(k,"peek")[2]==index+1 and gate(k)[2]==index+1
k=keys(str(uuid.uuid4()))
gate(k,"block","3000")
assert gate(k,"peek")[2]==5
print("PASS Redis 预检不扣额，共享窗口与冷却生效，最终仍需四窗原子许可")
