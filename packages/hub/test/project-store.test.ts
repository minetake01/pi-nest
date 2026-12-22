import { describe, expect, it } from "vitest";
import {
  ProjectAliasConflictError,
  ProjectNotFoundError,
} from "../src/errors.js";
import { SqliteHubDatabase } from "../src/db/sqlite.js";

async function openDatabase(): Promise<SqliteHubDatabase> {
  const database = new SqliteHubDatabase(":memory:");
  await database.initialize();
  return database;
}

describe("SqliteHubDatabase project store", () => {
  it("creates projects with normalized, de-duplicated aliases", async () => {
    const database = await openDatabase();
    const project = await database.createProject({
      name: "Repo",
      aliases: [
        "git@github.com:Foo/Bar.git",
        "https://github.com/foo/bar",
      ],
    });

    expect(project.aliases).toEqual(["https://github.com/foo/bar"]);
    expect(project.name).toBe("Repo");

    const bySsh = await database.findProjectByAlias(
      "ssh://git@github.com/Foo/Bar.git",
    );
    const byHttps = await database.findProjectByAlias(
      "https://github.com/foo/bar.git",
    );
    expect(bySsh?.project_id).toBe(project.project_id);
    expect(byHttps?.project_id).toBe(project.project_id);
    await database.close();
  });

  it("adds aliases idempotently and rejects cross-project conflicts", async () => {
    const database = await openDatabase();
    const project = await database.createProject({ name: "Repo" });
    const alias = "https://github.com/foo/bar.git";

    const added = await database.addProjectAlias(
      project.project_id,
      alias,
    );
    expect(added.aliases).toEqual(["https://github.com/foo/bar"]);
    const again = await database.addProjectAlias(
      project.project_id,
      "git@github.com:Foo/Bar.git",
    );
    expect(again.aliases).toEqual(["https://github.com/foo/bar"]);

    const other = await database.createProject({ name: "Other" });
    await expect(
      database.addProjectAlias(other.project_id, alias),
    ).rejects.toBeInstanceOf(ProjectAliasConflictError);
    await expect(
      database.createProject({ name: "Conflict", aliases: [alias] }),
    ).rejects.toBeInstanceOf(ProjectAliasConflictError);
    await database.close();
  });

  it("renames a project without changing what identifies it", async () => {
    const database = await openDatabase();
    const alias = "https://github.com/foo/bar";
    const project = await database.createProject({ name: "bar", aliases: [alias] });

    await database.setProjectName(project.project_id, "Website");

    expect(await database.findProjectByAlias(alias)).toEqual({
      ...project,
      name: "Website",
    });
    await database.close();
  });

  it("reports missing projects without fabricating one", async () => {
    const database = await openDatabase();
    expect(await database.getProject("missing")).toBeNull();
    await expect(
      database.addProjectAlias("missing", "https://github.com/a/b.git"),
    ).rejects.toBeInstanceOf(ProjectNotFoundError);
    await expect(
      database.setProjectName("missing", "Name"),
    ).rejects.toBeInstanceOf(ProjectNotFoundError);
    expect(
      await database.findProjectByAlias("https://github.com/a/b.git"),
    ).toBeNull();
    await database.close();
  });
});
