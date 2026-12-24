create table kv (key text primary key, value text not null, time_created integer not null, time_updated integer not null);
insert into kv values ('migration.v1-v2', '{"phase":"completed"}', 1796300000000, 1796300000000)
