import {
  Datagrid,
  TextField,
  NumberField,
  DateField,
  EditButton,
  DeleteButton,
  BooleanField,
  Show,
  TabbedShowLayout,
  Tab,
  ReferenceManyField,
  useNotify,
  Button,
  useRecordContext,
  Labeled,
  FunctionField,
} from "react-admin";
import ToggleButton from "./ToggleButton";
import RunButton from "./RunButton";
import StatusField from "./StatusField";
import { notifyByChoices, notifyOnChoices } from "./NotificationInput";
import { DuplicateButton } from "./DuplicateButton";
import ZeroDateField from "./ZeroDateField";
import { JsonCodeField } from "./JsonCodeField";
import JobIcon from "@mui/icons-material/Update";
import FullIcon from "@mui/icons-material/BatteryFull";
import ScheduleIcon from "@mui/icons-material/Schedule";
import SettingsIcon from "@mui/icons-material/Settings";
import NotificationsIcon from "@mui/icons-material/NotificationsOutlined";
import PlaylistPlayIcon from "@mui/icons-material/PlaylistPlay";
import CheckCircleIcon from "@mui/icons-material/CheckCircle";
import ErrorIcon from "@mui/icons-material/Error";
import HourglassEmptyIcon from "@mui/icons-material/HourglassEmpty";
import AccountTreeIcon from "@mui/icons-material/AccountTree";
import { Box, Card, CardContent, Typography, Chip, Tooltip } from "@mui/material";
import { useState } from "react";
import { apiUrl, httpClient } from "../dataProvider";
import { canUseJob } from "../access";
import { DownloadButton, executorFiles } from "../files";
import JobDependencyDiagram from "./JobDependencyDiagram";
import { pagePadding } from "../layout/Page";

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const SuccessField = (_props: { label?: string }) => {
  const record = useRecordContext();

  if (record && record["finished_at"] === "0001-01-01T00:00:00Z") {
    return (
      <Tooltip title="Running">
        <HourglassEmptyIcon color="info" />
      </Tooltip>
    );
  } else if (record && record["success"]) {
    return (
      <Tooltip title="Success">
        <CheckCircleIcon color="success" />
      </Tooltip>
    );
  } else {
    return (
      <Tooltip title="Failed">
        <ErrorIcon color="error" />
      </Tooltip>
    );
  }
};

const FullButton = ({ record }: any) => {
  const notify = useNotify();
  const [loading, setLoading] = useState(false);
  const handleClick = () => {
    setLoading(true);
    httpClient(`${apiUrl}/jobs/${record.job_name}/executions/${record.id}`)
      .then((response) => {
        if (response.status === 200) {
          notify("Success loading full output");
          return response.json;
        }
        throw response;
      })
      .then((data) => {
        record.output_truncated = false;
        record.output = data.output;
      })
      .catch((e) => {
        notify(`Can't load the full output. ${e.message}`, { type: "error" });
      })
      .finally(() => {
        setLoading(false);
      });
  };

  if (record.output_truncated === false) return record.output;

  return (
    <Button label="Load full output" onClick={handleClick} disabled={loading}>
      <FullIcon />
    </Button>
  );
};

// The time that a finished execution took.
const duration = ({ started_at, finished_at }: any) => {
  if (!finished_at || finished_at === "0001-01-01T00:00:00Z") return "-";
  const seconds = (Date.parse(finished_at) - Date.parse(started_at)) / 1000;
  if (seconds < 0.1) return "< 0.1s";
  if (seconds < 60) return `${seconds.toFixed(1)}s`;
  const minutes = Math.floor(seconds / 60);
  return minutes < 60 ? `${minutes}m ${Math.floor(seconds % 60)}s` : `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
};

const SpecialOutputPanel = () => {
  const record = useRecordContext();
  if (!record) return null;
  return (
    <Box
      sx={{
        p: 2,
        backgroundColor: "#1a202c",
        borderRadius: 1,
        fontFamily: "monospace",
        fontSize: "0.875rem",
        color: "#e2e8f0",
        whiteSpace: "pre-wrap",
        wordBreak: "break-word",
        maxHeight: 400,
        overflow: "auto",
      }}
    >
      {record.output_truncated && (
        <Box sx={{ mb: 2 }}>
          <FullButton record={record} />
        </Box>
      )}
      {record.output || "Nothing to show"}
      <Box sx={{ mt: 2, color: "#a0aec0", fontSize: "0.75rem" }}>
        Execution {record.id}, group {record.group}
      </Box>
    </Box>
  );
};

const SectionHeader = ({ icon: Icon, title }: { icon: any; title: string }) => (
  <Box
    sx={{
      display: "flex",
      alignItems: "center",
      gap: 1.5,
      mb: 2,
      pb: 1,
      borderBottom: "1px solid",
      borderColor: "divider",
    }}
  >
    <Box
      sx={{
        width: 36,
        height: 36,
        borderRadius: 1.5,
        background: "linear-gradient(135deg, #3182ce 0%, #2c5282 100%)",
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        color: "white",
      }}
    >
      <Icon fontSize="small" />
    </Box>
    <Typography variant="h6" sx={{ fontWeight: 600, color: "text.primary" }}>
      {title}
    </Typography>
  </Box>
);

const JobHeader = () => {
  const record = useRecordContext();
  if (!record) return null;

  return (
    <Box sx={{ mb: 1, p: { xs: 2, sm: 3 }, pb: 0 }}>
      <Box
        sx={{
          display: "flex",
          alignItems: { xs: "flex-start", sm: "center" },
          flexWrap: "wrap",
          gap: { xs: 1.5, sm: 2 },
        }}
      >
        <Box
          sx={{
            width: 48,
            height: 48,
            borderRadius: 2,
            background: "linear-gradient(135deg, #1a365d 0%, #2c5282 100%)",
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            color: "white",
            boxShadow: "0 4px 6px -1px rgba(26, 54, 93, 0.2)",
          }}
        >
          <JobIcon />
        </Box>
        <Box sx={{ minWidth: 0, flex: "1 1 260px" }}>
          <Typography
            variant="h5"
            sx={{ fontWeight: 600, color: "text.primary" }}
          >
            {record.displayname || record.name}
          </Typography>
          <Typography variant="body2" sx={{ color: "text.secondary" }}>
            {record.schedule || `After ${record.parent_job}`} {record.timezone && `(${record.timezone})`}
          </Typography>
        </Box>
        <Box>
          <StatusField />
        </Box>
        <Box sx={{ display: "flex", flexWrap: "wrap", gap: 0.5, ml: { sm: 0.5 } }}>
          {canUseJob(record, "run") && <RunButton />}
          {canUseJob(record, "manage") && <ToggleButton />}
          <EditButton />
          <DuplicateButton />
          <DeleteButton mutationMode="pessimistic" />
        </Box>
      </Box>
    </Box>
  );
};

const NextRunField = () => {
  const record = useRecordContext();
  if (record?.disabled) return <Chip size="small" label="Disabled" sx={{ width: "fit-content" }} />;
  // Without a next run the API returns year 1 or 1970
  if (!record?.next || Date.parse(record.next) <= 0) {
    return (
      <Typography variant="body2" color="text.secondary">
        {record?.schedule === "@manually" ? "Manual trigger" : "Not scheduled"}
      </Typography>
    );
  }
  return <DateField source="next" showTime />;
};

const FieldGroup = ({ children }: { children: React.ReactNode }) => (
  <Box
    sx={{
      display: "grid",
      gridTemplateColumns: { xs: "1fr", sm: "1fr 1fr", md: "1fr 1fr 1fr" },
      gap: 2,
      "& .RaLabeled-label": {
        fontSize: "0.75rem",
        fontWeight: 600,
        textTransform: "uppercase",
        letterSpacing: "0.05em",
        color: "text.secondary",
      },
    }}
  >
    {children}
  </Box>
);

const StyledJsonField = ({ source, label }: { source: string; label?: string }) => (
  <Box sx={{ mt: 2 }}>
    <Labeled label={label || source}>
      <JsonCodeField source={source} />
    </Labeled>
  </Box>
);

const ExecutorFiles = () => {
  const record = useRecordContext();
  const files = Object.entries(executorFiles(record?.executor, record?.name))
    .filter(([key]) => record?.executor_config?.[key]);
  if (!record || !files.length) return null;
  return (
    <Box sx={{ mt: 1 }}>
      {files.map(([key, fileName]) => (
        <DownloadButton key={key} text={record.executor_config[key]} fileName={fileName}>
          Download {fileName}
        </DownloadButton>
      ))}
    </Box>
  );
};

// An empty value is the first choice
const choiceName = (choices: { id: string; name: string }[], value?: string) =>
  (choices.find(({ id }) => id === value) ?? choices[0]).name;

const JobShow = (props: any) => (
  <Show
    actions={false}
    {...props}
    sx={{
      "& .RaShow-main": {
        p: pagePadding,
        width: "100%",
        maxWidth: 1600,
        mx: "auto",
        boxSizing: "border-box",
      },
    }}
  >
    <JobHeader />
    <TabbedShowLayout
      sx={{
        "& .RaTabbedShowLayout-content": {
          p: { xs: 1, sm: 3 },
        },
      }}
    >
      <Tab label="Summary" icon={<JobIcon />}>
        <Card sx={{ mb: 3 }}>
          <CardContent>
            <SectionHeader icon={ScheduleIcon} title="Schedule Information" />
            <FieldGroup>
              <Labeled label="Name">
                <TextField source="name" />
              </Labeled>
              <Labeled label="Display Name">
                <TextField source="displayname" emptyText="-" />
              </Labeled>
              <Labeled label="Timezone">
                <TextField source="timezone" emptyText="UTC" />
              </Labeled>
              <Labeled label="Schedule">
                <TextField source="schedule" />
              </Labeled>
              <Labeled label="Next Run">
                <NextRunField />
              </Labeled>
              <Labeled label="Status">
                <StatusField />
              </Labeled>
            </FieldGroup>
          </CardContent>
        </Card>

        <Card sx={{ mb: 3 }}>
          <CardContent>
            <SectionHeader icon={PlaylistPlayIcon} title="Execution History" />
            <FieldGroup>
              <Labeled label="Last Success">
                <DateField source="last_success" showTime emptyText="Never" />
              </Labeled>
              <Labeled label="Last Error">
                <DateField source="last_error" showTime emptyText="Never" />
              </Labeled>
              <Labeled label="Success Count">
                <NumberField source="success_count" />
              </Labeled>
              <Labeled label="Error Count">
                <NumberField source="error_count" />
              </Labeled>
              <Labeled label="Retries">
                <NumberField source="retries" />
              </Labeled>
              <Labeled label="Executions to keep">
                <NumberField source="keep_executions" emptyText="Cluster limit" />
              </Labeled>
              <Labeled label="Days to keep them">
                <NumberField source="keep_days" emptyText="Cluster limit" />
              </Labeled>
              <Labeled label="Concurrency">
                <TextField source="concurrency" />
              </Labeled>
            </FieldGroup>
          </CardContent>
        </Card>

        <Card sx={{ mb: 3 }}>
          <CardContent>
            <SectionHeader icon={NotificationsIcon} title="Notifications" />
            <FieldGroup>
              <Labeled label="When to notify">
                <FunctionField render={(job: any) => choiceName(notifyOnChoices, job.notify_on)} />
              </Labeled>
              <Labeled label="Notify with">
                <FunctionField render={(job: any) => job.notify_on === "never" ? "-" : choiceName(notifyByChoices, job.notify_by)} />
              </Labeled>
              <Labeled label="Telegram chats">
                <TextField source="telegram_chat_id" emptyText="Default chat" />
              </Labeled>
              <Labeled label="Email recipients">
                <FunctionField render={(job: any) => job.owner_email || "Default recipient"} />
              </Labeled>
            </FieldGroup>
          </CardContent>
        </Card>

        <Card sx={{ mb: 3 }}>
          <CardContent>
            <SectionHeader icon={SettingsIcon} title="Configuration" />
            <FieldGroup>
              <Labeled label="Ephemeral">
                <BooleanField source="ephemeral" />
              </Labeled>
              <Labeled label="Disabled">
                <BooleanField source="disabled" />
              </Labeled>
              <Labeled label="Starts At">
                <DateField source="starts_at" showTime emptyText="Not set" />
              </Labeled>
              <Labeled label="Expires At">
                <DateField source="expires_at" showTime emptyText="Not set" />
              </Labeled>
              <Labeled label="Executor">
                <TextField source="executor" />
              </Labeled>
              <Labeled label="Parent Job">
                <TextField source="parent_job" emptyText="None" />
              </Labeled>
              <Labeled label="Folder">
                <TextField source="folder" emptyText="None" />
              </Labeled>
              <Labeled label="Team">
                <TextField source="team" emptyText="None" />
              </Labeled>
            </FieldGroup>

            <StyledJsonField source="executor_config" label="Executor Config" />
            <ExecutorFiles />
            <StyledJsonField source="tags" label="Tags" />
            <StyledJsonField source="processors" label="Processors" />
            <StyledJsonField source="metadata" label="Metadata" />
            {window.DKRON_ACL_ENABLED && <StyledJsonField source="access" label="Shared with" />}
          </CardContent>
        </Card>
      </Tab>

      <Tab label="Executions" path="executions" icon={<PlaylistPlayIcon />}>
        <Card>
          <CardContent sx={{ p: 0, "&:last-child": { pb: 0 } }}>
            <ReferenceManyField
              reference="executions"
              target="jobs"
              label=""
            >
              <Datagrid
                rowClick="expand"
                bulkActionButtons={false}
                expand={<SpecialOutputPanel />}
                sx={{
                  "& .RaDatagrid-headerCell": {
                    backgroundColor: "#f7fafc",
                    fontWeight: 600,
                    fontSize: "0.75rem",
                    textTransform: "uppercase",
                    letterSpacing: "0.05em",
                    color: "#4a5568",
                  },
                  "& .RaDatagrid-rowCell": {
                    borderBottom: "1px solid #e2e8f0",
                  },
                  "& .RaDatagrid-expandedPanel": {
                    backgroundColor: "#f7fafc",
                  },
                }}
              >
                <SuccessField label="Result" />
                <DateField source="started_at" label="Started" showTime />
                <ZeroDateField source="finished_at" label="Finished" showTime />
                <FunctionField label="Duration" render={duration} />
                <TextField source="node_name" label="Node" sortable={false} />
                <NumberField source="attempt" label="Attempt" />
              </Datagrid>
            </ReferenceManyField>
          </CardContent>
        </Card>
      </Tab>

      <Tab label="Dependencies" path="dependencies" icon={<AccountTreeIcon />}>
        <JobDependencyDiagram />
      </Tab>
    </TabbedShowLayout>
  </Show>
);

export default JobShow;
