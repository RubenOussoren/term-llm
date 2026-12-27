(overview) => (topic = '') => {
  switch (topic) {
    case '':
      return overview;
    case 'tools':
      return `# Swarm tools

For custom tools, pass a self-contained inline ES module as \`source\` (up to 64 KiB), not a path and not alongside top-level \`agents\` or \`tools\`. The module must \`export default { agents, tools }\`. It cannot import modules or call parent host tools. Declare built-in board tools by name and custom tools as objects with \`name\`, \`description\`, an object JSON Schema in \`parameters\`, and \`execute(args, ctx)\` returning a JSON value.

\`\`\`js
return await swarm.run({ source: \`
export default {
  agents: [{ agent: 'developer', prompt: 'Call bump_counter once and report the result.', count: 2 }],
  tools: [{
    name: 'bump_counter',
    description: 'Increment the shared counter by one.',
    parameters: { type: 'object', properties: {}, additionalProperties: false },
    execute(args, ctx) {
      ctx.state.count = (ctx.state.count ?? 0) + 1;
      return { member: ctx.id, count: ctx.state.count };
    },
  }],
};
\` });
\`\`\`

\`ctx.id\` is the member's roster ID. Each tool call evaluates the module in a fresh cell, so module globals do not persist. Calls are serialized and successful calls carry forward JSON in \`ctx.state\`, shared by the custom tools and members of that run only.
`;
    case 'examples':
      return `# Swarm examples

Map distinct questions to member prompts; mix agent names or model overrides in the same array. Model overrides use an enabled \`provider:model\` selector, including a reasoning suffix when the provider supports it. The selector below is illustrative: use one admitted by your host or omit \`model\`.

\`\`\`js
const questions = [
  { agent: 'developer', question: 'Which inputs should be rejected?' },
  { agent: 'developer', question: 'Which error paths should be tested?', model: 'chatgpt:gpt-6.2-sol-medium' },
];
return await swarm.run({
  agents: questions.map(({ question, ...assignment }) => ({
    ...assignment,
    prompt: question + ' Post one useful finding with board_post and check board_read for overlap.',
  })),
  concurrency: 2,
});
\`\`\`
`;
    default:
      throw new Error("Unknown swarm help topic; use swarm.help(), swarm.help('tools'), or swarm.help('examples').");
  }
}
