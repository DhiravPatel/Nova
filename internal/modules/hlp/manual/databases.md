title: Databases
app: databases
module: DBS
words: sql, postgres, mysql, mariadb, sqlite, redis, mongodb, query, table, import, export
view: normal

[Databases](app:databases) shows the content, the health and the accounts of your databases.

? How do I connect a database?

Choose [Connect a database](do:databases/connect) and enter its address, or pick one that NOVA has found on this server. If the project already has the access data, NOVA can use them without showing you the password.

? How do I undo a change in a table?

Changes are collected until you write them, so **Take back changes of this row** is enough before that. Afterwards, NOVA keeps the old rows for a week under **Copies** if they are not too large.

? Why can I not change rows in this table?

The table has no unique key, so nobody can say which of two equal rows is meant. Add a primary key under **Structure**. The connection can also be one that may only read.

? How do I reach the database from my own computer?

Open the page **From my computer**. NOVA gives you an account and the command for an encrypted tunnel, so the port of the database stays closed.

## Queries

On a database marked as **Production**, NOVA asks before a query changes many rows. A query that takes longer than {value:dbs.time-limit-for-queries} is stopped unless you choose another limit.

## Covered values

Columns that seem to hold personal data are covered. Showing one of these values is recorded.
