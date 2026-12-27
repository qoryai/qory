// Package compose turns a stack into one flat tree: every entry once, from one module.
//
// A stack, [stack.Stack], defines an ordered list of modules and a target runtime. A
// compose file selects a base stack to take both from: [LoadBase] fetches the base and
// puts its modules first, closed, and [ComposeWith] refuses what an appended module ships
// beyond the base's extending block and any entry colliding with the base's. The compose
// file may leave entries out of a base module, [stack.Module.CheckoutExclude], which
// [ComposeWith] applies after the base's exclude or only block. A module is
// one directory of harness material. An entry is one atomic thing a module ships,
// identified by kind and name; the kinds are skills, agents, commands, output-styles,
// hooks, mcp and files. A module may also ship an AGENTS.md instruction file and settings
// fragments, and those merge across modules instead of colliding. [Compose] returns a
// [Result]: the modules with their pins and variants, one [Entry] per kind and name,
// every [Exclude] applied, the merged settings, the MCP servers and the joined
// instructions.
//
// # Composition order
//
// Compose walks the stack's modules in order and, for each one:
//
//  1. Resolves the source to a directory and a pin with [source.Resolve]: a path as it
//     stands, or a git ref resolved to a commit, fetched into the cache and pinned by it.
//  2. Reads the module's qory-module.yaml, or a plugin's plugin.json, with
//     [module.ReadManifest], which defines the module's name; a directory with neither is
//     not a module. An entry that lists the
//     module by name must use the manifest's name, and a name composes once.
//  3. Picks the variant with [module.SelectVariant]: the stack's forced variant, else the
//     one named like the target runtime, else the manifest's default, else the module
//     root.
//  4. Reads the entries, the settings fragments, the MCP servers and AGENTS.md with
//     [module.Read]. A variant redirects entry kinds only; settings and AGENTS.md come
//     from the module root.
//  5. Applies the module's excludes, then, for a base module, the excludes of the
//     compose file. An exclude that selects nothing the module ships fails the compose,
//     so a module that stops shipping an entry is noticed.
//  6. Merges the module's settings fragments into the result, appends its AGENTS.md, and
//     adds the variables its manifest exports, each as
//     $QORY_HARNESS_HOME/modules/<name>/<path>, or an absolute path, as written. Two modules exporting one name with
//     different values fail the compose, unless [Options.Env] lists it; the
//     configuration's variables are written over the modules' at the end.
//
// A plugin has no settings file for the rules that let a run use its entries. After the
// collision check, Compose adds an allow rule to the merged Claude Code settings for each
// skill, command and agent that it composed from the plugin.
//
// After the last module, Compose refuses a collision: a kind and name that more than one
// module provides after its excludes fails with a [*CollisionError]. There is no
// last-wins, no rename and no precedence by module order. Excludes are applied per module
// before the check, so an exclude is the only way to resolve a collision. Compose then
// sorts the entries by kind and name. It checks that no workflow of the stack starts an
// agent role that nothing fills, failing with the role and the workflow, then that every
// role, requirement and reference resolves against the entries, failing with an
// [*UnresolvedError] that lists every one that does not, and that each workflow has its
// skill or command. It then checks every agent that fills a role against the role's
// contracts, failing with each part an agent lacks, and joins the instruction files with
// a blank line between them and a trailing newline.
//
// # References and roles
//
// A document refers to another entry it dispatches by a reference, ${qory:<kind>/<name>},
// which [module.Read] collects per entry into [Entry.References]. A reference is a
// requirement: it joins the manifest's requires as a [Need], an only follows it within
// the module, and the check after the last module wants it composed. The name may be a
// role, one no entry has, set to the entry filling it in three layers, each replacing
// the name of the one before: the bind of the base, the provides of the modules, and the
// bind of the document composed, [Result.Bind] and [Result.Roles]. Every manifest is read
// before the first module's entries, so an only follows a role a later module provides,
// when the role has one name while the only blocks are followed. While they are, a
// provided entry that the providing module's exclude lists, or the exclude that a
// checkout's qory.yaml lists for it, provides nothing. One that the providing module's
// only leaves out still counts: it fills its role, or, when another module provides a
// different name, the role keeps the name of the layer below, and the only blocks follow
// neither provider. To drop a provider, list its entry under exclude. The roles are
// set again after the last module, when a provided entry that a block left out provides
// nothing and two modules that provide one role with different names fail, unless the
// document's bind sets it. A reference to a role is checked against the entry
// that fills it, and a role is checked to select a composed entry and no entry's name.
//
// A role that a module's roles declares many is a group role, [Result.Groups]: its
// members are the base's bind list, then each module's provides list in module order,
// each name once, and the document's bind list replaces them. A reference to a group
// needs each member, resolves to the members' names joined by ", ", and fails the compose
// in frontmatter and for a group with no member. A reference resolves within the composed
// entries and the roles alone: it never brings in a module the stack did not list. The text is left as written in the result; a renderer resolves it
// per delivery path with [Result.Substitute], passing in the name the program registers
// an entry under on that path.
//
// The first module that fails ends the compose. Compose returns that error and no result.
//
// # Merging settings
//
// A fragment is settings/<runtime>/<file>, where <file> is the target file that runtime
// reads and its extension decides the format. Compose reads .json and .toml and refuses
// any other extension. A TOML document is decoded into the
// map and list types the JSON decoder produces, so both formats merge under the same
// rules. Fragments for the same runtime and the same target file merge in module order:
//
//   - Maps merge by key, at every depth.
//   - A list under the top-level key permissions concatenates and drops duplicates.
//   - A list under the top-level key hooks concatenates.
//   - Every other list, and every scalar, is one value: the first module sets it and a
//     later module may repeat it. A later module setting it to a different value, or to a
//     value of another shape, fails the compose with
//     settings/<runtime>/<file>: <dotted.key.path> is set by modules <a> and <b> with
//     different values. Values are compared with reflect.DeepEqual after decoding.
//   - A key of the top-level env map that [Options.Env] lists takes the configuration's
//     value, whatever the fragments set, and never collides. An env key a fragment sets
//     and a module manifest exports with a different value fails the compose after the
//     last module with settings/<runtime>/<file>: env.<NAME> is set by module <a> and
//     exported by module <b> with different values, unless [Options.Env] lists it.
//   - Two list elements count as duplicates when they print the same, so the string "1"
//     and the number 1 are one permission.
//
// The list rule follows its top-level key into the whole subtree under it: every list
// under permissions drops duplicates and every list under hooks concatenates, however
// deep.
//
// # $QORY_HARNESS_HOME
//
// A settings fragment refers to a hook script as $QORY_HARNESS_HOME/hooks/<file>, and a
// module's other files as $QORY_HARNESS_HOME/modules/<name>/<path>. Merging keeps that
// text as written, which is what the report shows. [Result.SettingsFor], [Result.MCPFor]
// and [Result.EnvFor] replace every occurrence of the literal $QORY_HARNESS_HOME, braced
// or not, inside a string with the home path, at any depth, and return a copy the caller
// owns. [Result.Settings] and [Result.MCP] are shared: a caller reads them and does not
// write to them.
//
// # $QORY_NODE
//
// A settings fragment starts node as $QORY_NODE, not braced. [Result.SettingsFor] replaces
// it inside every string with [Result.Node], so also in each element of a hook's args: the
// image's node for a walled run, the node on the PATH otherwise. Only a
// compose with $QORY_NODE in a fragment looks for node, and with no wall and no node on
// the PATH it fails.
//
// # Using it
//
// A caller loads a stack, composes it, and matches the collision with errors.As:
//
//	p, err := stack.Load(stack.FileName)
//	if err != nil {
//		return err
//	}
//	res, err := compose.Compose(p)
//	var collision *compose.CollisionError
//	if errors.As(err, &collision) {
//		// collision.Collisions lists the modules, collision.Suggest the excludes.
//	}
package compose
