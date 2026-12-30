# A garden

The notes of a walk, and what they come to.

<!-- diagram: start -->
```mermaid
flowchart TB
  N1["Walking the garden"]:::private
  N2(["<b>read-bed</b><br/>Read each bed's unread note"]):::model
  N3(["<b>advise</b><br/>Ask for advice when the sheet has changed"]):::model
  N4(["<b>look</b><br/>Look at the advice once more"]):::model
  N5["Working in the garden"]:::private

  N1 --> N2
  N2 --> N3
  N3 -->|"only when there is advice"| N4
  N4 --> N5
  N3 -->|"otherwise"| N5

  classDef model fill:#dbe9ff,stroke:#3b6fb6,color:#1a1a1a
  classDef private stroke-dasharray: 5 5
```

Blue boxes are model prompts; dashed boxes are steps handled outside this project. The fixed rules that run between prompts are documented in each workflow's `README.md`.
<!-- diagram: end -->

This project is a test of the runner.
