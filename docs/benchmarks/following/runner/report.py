"""Pack raw benchmark evidence and derive pooled counters. No input other than the run directory."""
import collections,csv,gzip,json,math
from pathlib import Path
def load(pattern):
    for f in sorted(Path("raw").glob(pattern)):
        with f.open() as stream:
            for line in stream:
                yield json.loads(line)
def dump(name,rows):
    with gzip.open(name+'.jsonl.gz','wt') as out:
        for r in rows:print(json.dumps(r,separators=(',',':')),file=out)
def table(name,rows):
    with open(name+'.csv','w') as f:
        w=csv.DictWriter(f,fieldnames=rows[0].keys())
        w.writeheader()
        for r in rows:w.writerow({k:round(v,4) if isinstance(v,float) else v for k,v in r.items()})
def summary(g):
    total=lambda k:sum(x[k] for x in g)
    dt=total("Elapsed");n=total("N")
    item=g[0]
    avg=lambda k:total(k)/n
    peak=lambda k:max(x[k] for x in g)
    values=sorted(r[0] for x in g for r in x['Detail'])
    q=lambda p:values[math.ceil(n*p/100)-1]/1000
    out={k:item[k] for k in ['Size','Mode','Clients','Name','Version']}
    out.update(Rounds=len(g),N=n,Time_s=dt/1e6,RPS=n*1e6/dt,ValidRPS=(n-total('Wrong')-total('Errors'))*1e6/dt,
               P50_ms=q(50),P95_ms=q(95),P99_ms=q(99),Errors=total('Errors'),Error_pct=avg('Errors')*100,Wrong=total('Wrong'),Wrong_pct=avg('Wrong')*100,
               SQL_req=avg('SQL'),SQL_ms=avg('SQLus')/1000,Pull_ms=avg('Pullus')/1000,Page_ms=avg('Pageus')/1000,
               Window_pct=avg('Window')*100,Full_pct=avg('Full')*100,Retry_pct=avg('Retry')*100,
               Over32_pct=avg('Overflow')*100 if item['Version']=='B' else '',
               RedisBatches_req=avg('Batches'),ClientCommands_req=avg('Commands'),RedisFailures_req=avg('RedisErrors'),
               ServerCommands_req=sum(t['Calls'] for x in g for t in x['Server'].values())/n,
               Server_us_req=sum(t['Us'] for x in g for t in x['Server'].values())/n,
               Redis_ms_req=avg('RedisUs')/1000,Index_ms_req=avg('IndexUs')/1000,Dials_req=avg('Dials'),
               Tx_B_req=avg('Tx'),Rx_B_req=avg('Rx'),Pool_mean=total('SumInUse')/total('Samples'),Pool_max=peak('MaxInUse'),
               WaitCount=total('WaitCount'),Wait_ms=total('WaitUs')/1000,Go_cores=total('CPU')/dt,MySQL_cores=total('MyCPU')/dt,Redis_cores=total('RdCPU')/dt,
               GoRSS_MiB=peak('RSS')/2**20,MySQL_MiB=peak('MyMem')/2**20,Redis_MiB=peak('RdMem')/2**20,Goroutines=peak('GoMax'))
    return out
def main():
    rows=list(load('*/m-*.jsonl'))
    groups=collections.defaultdict(list)
    for x in rows:
        assert x['N']==len(x['Detail'])
        assert (x['Errors'],x['Wrong'])==tuple(sum(d[1]==i for d in x['Detail']) for i in (1,2))
        assert x['SQL']==sum(d[2] for d in x['Detail'])
        groups[tuple(x[k] for k in ['Size','Mode','Clients','Name','Version'])].append(x)
    summaryrows=[summary(groups[k]) for k in sorted(groups)]
    table('summary',summaryrows)
    dump('measurements',rows)
    plans=list(load('*/plan-*.jsonl'))
    dump('plans',plans)
    table('scans',[{k:v for k,v in x.items() if k not in ('SQL','Plan')} for x in plans])
    with open("checks.jsonl","w") as f:
        for p in sorted(Path('raw').glob('*/check-*.jsonl')):
            for x in map(json.loads,p.open()):
                print(json.dumps(dict(Mode=p.stem.split('-')[1],**x),separators=(',',':')),file=f)
    with open("requests.jsonl","w") as f:
        for p in sorted(Path('raw').glob('*/requests.jsonl')):
            for x in map(json.loads,p.open()):
                x['Expected']=bytes(x['Expected']).hex()
                print(json.dumps(dict(Size=int(p.parent.name),**x),separators=(',',':')),file=f)
    for v in 'ABC':
        z=[x for x in rows if x['Version']==v]
        print(v,'runs',len(z),*(sum(x[k] for x in z) for k in ['N','Errors','Wrong']))
    for r in summaryrows:
        if r['Name']=='mixed' or (r['Size']==300000 and r['Mode']=='normal' and r['Version']!='A'):
            print(*(round(r[k],2) if isinstance(r[k],float) else r[k] for k in ('Size','Mode','Clients','Name','Version','N','RPS','P50_ms','P95_ms','P99_ms','Error_pct','Wrong_pct','SQL_req','Window_pct','Full_pct','Retry_pct','WaitCount')))
    if any(x['Wrong'] or x['Errors'] for x in rows if x['Version'] in ('B','C')):
        raise SystemExit('Correctness regression in B or C. See measurements.jsonl.gz')
    for key,group in groups.items():
        by_round = sorted((r['Round'],r['N']) for r in group)
        for v in 'ABC':
            other = groups.get((*key[:-1],v),[])
            if sorted((r['Round'],r['N']) for r in other) != by_round:
                raise SystemExit(f'Unmatched comparison at {key}')
if __name__=='__main__':main()
