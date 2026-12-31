package runner

import (
	"encoding/json"
	"errors"

	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

func toRow(e *entry) db.InsertRunParams {
	var restore *string
	if e.Restore != nil {
		s := repository.JSON(e.Restore)
		restore = &s
	}
	return db.InsertRunParams{
		ID: e.ID, Kind: e.Kind, State: e.State, RunTrigger: e.Trigger,
		JobID: e.JobID, JobName: e.JobName, DestinationID: e.DestinationID, DestinationName: e.DestinationName,
		FromID: e.FromID, FromName: e.FromName, FirstBackup: e.First, FullRead: e.FullRead,
		Queued: repository.Time(e.Queued), Started: repository.OptTime(e.Started), Finished: repository.OptTime(e.Finished),
		At: repository.Time(when(e.Run)), Added: e.Added, FilesNew: e.FilesNew, FilesChanged: e.FilesChanged,
		Unreadable: int64(e.Unreadable), Carried: repository.JSON(e.Carried), Copied: int64(e.Copied), Sent: e.Sent,
		Removed: int64(e.Removed), Freed: e.Freed, Unused: e.Unused, Downloaded: e.Downloaded,
		Percent: int64(e.Percent), ReadBytes: e.Read, Damaged: int64(e.Damaged), Restore: restore, Detail: e.Detail,
		Steps: repository.JSON(e.Steps), RunKey: e.Key, Again: e.Again, Unreachable: e.Unreachable,
	}
}

func fromRow(row db.Run) (*entry, error) {
	e := &entry{Run: Run{
		ID: row.ID, Kind: row.Kind, State: row.State, Trigger: row.RunTrigger,
		JobID: row.JobID, JobName: row.JobName, DestinationID: row.DestinationID, DestinationName: row.DestinationName,
		FromID: row.FromID, FromName: row.FromName, First: row.FirstBackup, FullRead: row.FullRead,
		Added: row.Added, FilesNew: row.FilesNew, FilesChanged: row.FilesChanged, Unreadable: int(row.Unreadable),
		Copied: int(row.Copied), Sent: row.Sent, Removed: int(row.Removed), Freed: row.Freed, Unused: row.Unused,
		Downloaded: row.Downloaded, Percent: int(row.Percent), Read: row.ReadBytes, Damaged: int(row.Damaged),
		Detail: row.Detail,
	}, Key: row.RunKey, Again: row.Again, Unreachable: row.Unreachable}
	var errs []error
	var err error
	e.Queued, err = repository.ParseTime(row.Queued)
	errs = append(errs, err)
	e.Started, err = repository.ParseOptTime(row.Started)
	errs = append(errs, err)
	e.Finished, err = repository.ParseOptTime(row.Finished)
	errs = append(errs, err, json.Unmarshal([]byte(row.Carried), &e.Carried), json.Unmarshal([]byte(row.Steps), &e.Steps))
	if row.Restore != nil {
		errs = append(errs, json.Unmarshal([]byte(*row.Restore), &e.Restore))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return e, nil
}
