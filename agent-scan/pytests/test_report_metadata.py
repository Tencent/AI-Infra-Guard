from agent_scan.core.report import generate_report_from_xml


def test_report_keeps_evaluation_model_name():
    report = generate_report_from_xml(vuln_text="", model_name="evaluation-model")

    assert report.model_dump()["model_name"] == "evaluation-model"
