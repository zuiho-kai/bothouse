"""拆事实单元（facts.py，#2727）用的提示词。

前两条逐字照 Schema-Mem 原件（github.com/JiajunZhu530/Schema-Mem 提示词文件里的 analysis_prompt、
extract_propositions_prompt；论文 arXiv 2612.03541 表 12）。

第三条（批量核对链接）照原件 batch_evolution_prompt 的结构和输入写法（新记忆 + 各自的近邻，一次问完、按 memory_index 回），
只留「strengthen 时列出相关近邻」这一半；原件还要模型改写新记忆的内容（content_to_update）和近邻的内容
（update_neighbor），我们不抄：记忆不删不改（用户定的 R-memory）。和近邻冲突的，新记忆标「更正」追加，旧记忆原样留着。
"""

ANALYSIS = """
Generate a structured analysis of the following content by:
1. Identifying and extracting keywords, including nouns, noun phrases, and phrases containing numerical values or time information.
2. Generating a context summary that synthesizes the "Prior Context" with the current "Content for Analysis"
3. Creating relevant categorical tags

Format the response as a JSON object:
{
    "keywords": [
        // Extract all nouns, noun phrases, and phrases containing numbers (e.g., "50%", "3 items") or time (e.g., "10 AM", "last year").
        // Extract ONLY from "Content for Analysis"
    ],
    "context":
        // one sentence summarizing that clearly states what the speaker means in the Content for Analysis
    "tags": [
        // several broad categories/themes for classification
        // Include domain, format, and type tags
        // At least three tags, but don't be too redundant.
    ]
}
"""

PROPOSITIONS = """
You are an expert Information Extraction system.

**Task:**
Analyze the [Dialogue] and the provided [Entity List].
Break down the information involving these entities into distinct Propositions (factual statements).
Use the optional [Context] section to better interpret the meaning or reference of the current dialogue.

**Constraints:**
1. **Coverage**: Try to ensure every entity in the [Entity List] appears in at least one proposition, provided there is factual context in the dialogue.
2. **Grouping**: For each proposition, list strictly the entities from the [Entity List] that participate in that specific fact.
3. **Independence**: Each proposition should describe a single event, relationship, or attribute.
4. **Context Use**: If the [Dialogue] contains references (e.g., pronouns or ellipsis) or implicit facts that can only be resolved using [Context], use that context to interpret and generate accurate propositions.
5. **Context Preference**: In case of ambiguity in the [Dialogue], prefer interpretations that are coherent with the [Context], if provided.
6. **Entity Explanation**: If any entity (or its referents, such as pronouns or descriptive phrases) appears multiple times across the [Context] and [Dialogue], generate a separate explanatory proposition for such entity that explains its meaning, role, or relevance based on information from both sources.

[Context]:
{context}

[Dialogue]:
{dialogue}

[Entity List]:
{keywords}"""

# 原件靠接口的输出格式参数约束结构；我们的路由（free_ask）只收一段文字，把同一份结构写进提示词
PROPOSITIONS_FORMAT = """

Return a JSON object: {"propositions": [{"statement": "A complete factual proposition expressed in natural language.",
"predicates": ["the predicate(s) of the proposition"], "augments": ["the arguments of the proposition"]}]}"""

LINK = '''
You are an AI memory evolution agent responsible for managing and evolving a knowledge base.
Analyze MULTIPLE new memory according to content and keywords, also with their several nearest neighbors memory.
Make batch decisions about their connections.

For each new memory, determine:
1. Which neighbors are truly related to the new memory (the same person, event, object, plan or topic, so that reading them together helps answer a question)? List only those neighbor indexes in "suggested_connections"; leave out neighbors that merely share a word.
2. Does the new memory contradict or supersede any neighbor (the same fact, later changed)? List those neighbor indexes in "corrects".
Do not rewrite any memory: existing memories are never changed, and the new memory keeps its own content.

=== NEW MEMORIES TO PROCESS ===
{batch_memories}

Return your decisions as a JSON object with the following structure:
{{
    "decisions": [
        {{
            "memory_index": 0,
            "suggested_connections": [0, 1],
            "corrects": []
        }},
        ...
    ]
}}

IMPORTANT: Process ALL {num_memories} memories and return exactly {num_memories} decisions.
'''
