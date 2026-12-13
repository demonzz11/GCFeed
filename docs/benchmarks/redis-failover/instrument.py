from pathlib import Path
f=Path("redis/redis.go")
s=f.read_text()
s=s.replace("internal.Sleep(ctx, c.retryBackoff(attempt))","benchSleep(ctx, c.retryBackoff(attempt))")
s+="""
var sleepNs, sleeps atomic.Int64
func benchSleep(ctx context.Context,d time.Duration) error {
 start:=time.Now()
 err:=internal.Sleep(ctx,d)
 sleepNs.Add(time.Since(start).Nanoseconds())
 sleeps.Add(1)
 return err
}
func BenchReset()(int64,int64,int64,int64){
 return sleeps.Swap(0),sleepNs.Swap(0)/1000,pool.DialSleeps.Swap(0),pool.DialNs.Swap(0)/1000
}
"""
f.write_text(s)
f=Path("redis/internal/pool/pool.go")
s=f.read_text().replace("backoffDuration := p.dialRetryBackoff(attempt)","start:=time.Now()\n backoffDuration := p.dialRetryBackoff(attempt)").replace("// Continue with retry\n\t\t\t\t}","// Continue with retry\n\t\t\t\t}\n DialSleeps.Add(1); DialNs.Add(time.Since(start).Nanoseconds())")
assert s.count("DialSleeps.Add")==1
f.write_text(s+"\nvar DialSleeps,DialNs atomic.Int64\n")
