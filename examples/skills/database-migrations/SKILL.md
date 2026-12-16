---
name: "database-migrations"
description: "Change a project's database schema or stored data safely. Use when a task adds, removes or alters tables, columns, indexes or constraints, or moves existing data."
---

# Database migrations

1. Read the data model, the newest migrations and how the project applies them before writing. Follow its naming, numbering and tooling.
2. Never edit a migration that already ran anywhere, and treat one that is committed as already run. Add a new one after it.
3. Think of the rows that already exist: a new required column needs a default or a backfill, and a new constraint must hold for the old data.
4. Say before you do it when a migration drops or rewrites data. Never run one against a shared or production database unless the user asked for exactly that.
5. Update what reads and writes the changed tables: queries, models, generated code, and the types clients receive.
6. Prove it on a throwaway database twice: from empty, and from the previous schema with some rows in it. Then run the tests of the code that uses it.
