-- @testcase: Bounded parent-to-child PICK after a clone in the same transaction
drop snapshot if exists pick34787_lo;
drop snapshot if exists pick34787_hi;
drop database if exists pick34787_dst;
drop database if exists pick34787_src;
create database pick34787_src;
use pick34787_src;
create table parent(k int, tag varchar(8), v int, a vecf32(2), n int, primary key(k,tag));
insert into parent values (1,'a',5,'[1,2]',null);
begin;
update parent set v=10 where k=1;
insert into parent values (2,'b',20,'[2,3]',null),(3,'c',30,'[3,4]',null),(4,'d',40,'[4,5]',null);
data branch create database pick34787_dst from pick34787_src;
data branch create table clean from parent;
data branch create table dirty from parent;
update dirty set n=99 where k=1;
delete from dirty where k=2;
update dirty set a='[9,9]' where k=4;
insert into dirty values (5,'e',55,'[5,5]',null);
commit;
update dirty set v=99 where k=3;

create snapshot pick34787_lo for account sys;
update parent set v=52, a='[5,2]' where k in (1,2,3);
delete from parent where k=4;
insert into parent values (5,'e',50,'[5,6]',null),(6,'f',60,'[6,7]',null);
create snapshot pick34787_hi for account sys;
update parent set v=1234 where k=1;

-- The same commit produced both copies. Exercise the composite KEYS path,
-- nullable payload, an inherited deletion, and a new source key.
data branch pick parent into clean between snapshot pick34787_lo and pick34787_hi keys((1,'a'),(4,'d')) when conflict fail;
select k,tag,v,a,n from clean order by k,tag;
data branch pick parent into clean between snapshot pick34787_lo and pick34787_hi keys((2,'b'),(5,'e')) when conflict skip;
data branch pick parent into clean between snapshot pick34787_lo and pick34787_hi keys((3,'c'),(6,'f')) when conflict accept;
select k,tag,v,a,n from clean order by k,tag;
data branch pick parent into pick34787_dst.parent between snapshot pick34787_lo and pick34787_hi;
select k,tag,v,a,n from pick34787_dst.parent order by k,tag;

-- Commit divergence and later writes use the same conflict modes.
-- @regex("conflict: parent INSERT and dirty INSERT on pk", true)
data branch pick parent into dirty between snapshot pick34787_lo and pick34787_hi when conflict fail;
select k,tag,v,a,n from dirty order by k,tag;
data branch pick parent into dirty between snapshot pick34787_lo and pick34787_hi when conflict skip;
select k,tag,v,a,n from dirty order by k,tag;
data branch pick parent into dirty between snapshot pick34787_lo and pick34787_hi keys((1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')) when conflict accept;
select k,tag,v,a,n from dirty order by k,tag;

drop snapshot pick34787_hi;
drop snapshot pick34787_lo;
drop database pick34787_dst;
drop database pick34787_src;
select count(*) as remaining_databases from mo_catalog.mo_database where account_id=0 and datname in ('pick34787_src','pick34787_dst');
select count(*) as remaining_tables from mo_catalog.mo_tables where account_id=0 and reldatabase in ('pick34787_src','pick34787_dst');
select count(*) as remaining_snapshots from mo_catalog.mo_snapshots where sname in ('pick34787_lo','pick34787_hi') or database_name in ('pick34787_src','pick34787_dst');
